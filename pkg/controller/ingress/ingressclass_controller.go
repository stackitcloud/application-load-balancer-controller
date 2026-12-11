package ingress

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress/diff"
	"github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress/spec"
	"github.com/stackitcloud/application-load-balancer-controller/pkg/stackit"
	stackitconfig "github.com/stackitcloud/application-load-balancer-controller/pkg/stackit/config"
	albsdk "github.com/stackitcloud/stackit-sdk-go/services/alb/v2api"
	certsdk "github.com/stackitcloud/stackit-sdk-go/services/certificates/v2api"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	// finalizerName is the name of the finalizer that is added to Ingress and IngressClass
	finalizerName = "stackit.cloud/alb-ingress"
	// controllerName is the name of the ALB controller that the IngressClass should point to for reconciliation
	controllerName = "stackit.cloud/alb-ingress"

	// readyRequeueInterval defines how often the controller should check for the ALB to become ready.
	readyRequeueInterval = 10 * time.Second
	// deletedRequeueInterval defines how often the controller should for the ALB to get deleted.
	deletedRequeueInterval = 10 * time.Second
	// errorRequeueInterval defines how often the controller should for the ALB that is in error.
	errorRequeueInterval = 5 * time.Minute
)

// IngressClassReconciler reconciles a IngressClass object
type IngressClassReconciler struct { //nolint:revive // Naming this ClassReconciler would be confusing.
	Client            client.Client
	Recorder          events.EventRecorder
	ALBClient         stackit.ApplicationLoadBalancerClient
	CertificateClient stackit.CertificatesClient
	ALBConfig         stackitconfig.ALBConfig
}

func (r *IngressClassReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)
	ingressClass := &networkingv1.IngressClass{}
	err := r.Client.Get(ctx, req.NamespacedName, ingressClass)
	if err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Check if the IngressClass points to the ALB controller
	if ingressClass.Spec.Controller != controllerName {
		// If this IngressClass doesn't point to the ALB controller, ignore this IngressClass
		return ctrl.Result{}, nil
	}

	log.V(2).Info("Reconciling IngressClass")

	if !ingressClass.DeletionTimestamp.IsZero() {
		res, err := r.handleIngressClassDeletion(ctx, ingressClass)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to handle IngressClass deletion: %w", err)
		}
		return res, nil
	}

	// Add finalizer to the IngressClass if not already added.
	if controllerutil.AddFinalizer(ingressClass, finalizerName) {
		err := r.Client.Update(ctx, ingressClass)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to add finalizer to IngressClass: %w", err)
		}
		ctrl.LoggerFrom(ctx).Info("Added finalizer")
	}

	alb, err := r.reconcileALBResources(ctx, ingressClass)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to reconcile ALB resources: %w", err)
	}

	if alb == nil {
		return ctrl.Result{}, nil
	}

	if requeue := r.checkStatus(ingressClass, alb); !requeue.IsZero() {
		return requeue, nil
	}

	err = r.updateStatus(ctx, ingressClass, alb)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to update ingress status: %w", err)
	}

	return ctrl.Result{}, nil
}

func (r *IngressClassReconciler) checkStatus(ingressClass *networkingv1.IngressClass, alb *albsdk.LoadBalancer) ctrl.Result {
	albStatus := ptr.Deref(alb.Status, "unknown")

	if albStatus == albsdk.LOADBALANCERSTATUS_STATUS_READY {
		return ctrl.Result{}
	}

	if albStatus == albsdk.LOADBALANCERSTATUS_STATUS_ERROR {
		var errMessages []string
		for _, lbErr := range alb.GetErrors() {
			errMessages = append(errMessages, fmt.Sprintf("[%s] %s", lbErr.GetType(), lbErr.GetDescription()))
		}

		r.Recorder.Eventf(ingressClass, nil, corev1.EventTypeWarning, "AlbInError", "Reconciling", "ALB is in error state: %s", strings.Join(errMessages, "; "))
		return ctrl.Result{RequeueAfter: errorRequeueInterval}
	}

	r.Recorder.Eventf(ingressClass, nil, corev1.EventTypeNormal, "AlbNotReady", "Reconciling", "ALB is in status %q", albStatus)
	// ALB is not yet ready, requeue
	return ctrl.Result{RequeueAfter: readyRequeueInterval}
}

// updateStatus updates the status of the Ingresses with the ALB IP address
func (r *IngressClassReconciler) updateStatus(
	ctx context.Context, ingressClass *networkingv1.IngressClass, alb *albsdk.LoadBalancer) error {
	var albIP string
	if alb.ExternalAddress != nil && *alb.ExternalAddress != "" {
		albIP = *alb.ExternalAddress
	} else if alb.Options != nil && alb.Options.PrivateNetworkOnly != nil &&
		*alb.Options.PrivateNetworkOnly && alb.PrivateAddress != nil && *alb.PrivateAddress != "" {
		albIP = *alb.PrivateAddress
	}

	if albIP == "" {
		return fmt.Errorf("alb %s is ready but has no IPs", ptr.Deref(alb.Name, ""))
	}

	ingresses, err := r.getIngressesForIngressClass(ctx, ingressClass)
	if err != nil {
		return fmt.Errorf("failed to get ingresses: %w", err)
	}

	for i := range ingresses {
		ingress := &ingresses[i]
		before := ingress.DeepCopy()

		ingress.Status.LoadBalancer.Ingress = []networkingv1.IngressLoadBalancerIngress{
			{
				IP: albIP,
			},
		}

		if apiequality.Semantic.DeepEqual(before, ingress) {
			continue
		}
		patch := client.MergeFrom(before)
		if err := r.Client.Status().Patch(ctx, ingress, patch); err != nil {
			return fmt.Errorf("failed to patch ingress status object: %w", err)
		}
	}

	return nil
}

func (r *IngressClassReconciler) getIngressesForIngressClass(ctx context.Context, ingressClass *networkingv1.IngressClass) ([]networkingv1.Ingress, error) {
	ingresses := networkingv1.IngressList{}
	if err := r.Client.List(ctx, &ingresses, client.MatchingFields{fieldIndexIngressClass: ingressClass.Name}); err != nil {
		return nil, err
	}
	return ingresses.Items, nil
}

// handleIngressClassDeletion handles the deletion of IngressClass resource.
// It does not wait until all ingresses are deleted. It just removes the status from the ingresses and removes the ALB.
// If this blocked the IngressClass would be there forever as there is no ownerReference in the ingresses.
func (r *IngressClassReconciler) handleIngressClassDeletion(
	ctx context.Context,
	ingressClass *networkingv1.IngressClass,
) (ctrl.Result, error) {
	if err := r.wipeIngressStatus(ctx, ingressClass); err != nil {
		return ctrl.Result{}, err
	}

	alb, err := r.ALBClient.GetLoadBalancer(ctx, r.ALBConfig.Global.ProjectID, r.ALBConfig.Global.Region, spec.LoadBalancerName(ingressClass))
	if err != nil && !stackit.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("failed to get ALB from API: %w", err)
	}
	if !stackit.IsNotFound(err) && ptr.Deref(alb.Status, "") != albsdk.LOADBALANCERSTATUS_STATUS_TERMINATING {
		// The API returns 200 if the load balancer doesn't exist.
		err = r.ALBClient.DeleteLoadBalancer(ctx, r.ALBConfig.Global.ProjectID, r.ALBConfig.Global.Region, spec.LoadBalancerName(ingressClass))
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to delete load balancer: %w", err)
		}
		ctrl.LoggerFrom(ctx).Info("Deleted load balancer. Waiting for it to be deleted.")
		return ctrl.Result{RequeueAfter: deletedRequeueInterval}, nil
	}
	if !stackit.IsNotFound(err) {
		r.Recorder.Eventf(ingressClass, nil, corev1.EventTypeNormal, "WaitingForDeletion", "DeletingALB",
			"Waiting for ALB to be deleted before removing referenced certificates.")
		return ctrl.Result{RequeueAfter: deletedRequeueInterval}, nil
	}

	ingressClassCertificates, err := r.getCertificatesForIngressClass(ctx, ingressClass)
	if err != nil {
		return ctrl.Result{}, err
	}
	for i := range ingressClassCertificates {
		cert := &ingressClassCertificates[i]
		if err := r.CertificateClient.DeleteCertificate(ctx, r.ALBConfig.Global.ProjectID, r.ALBConfig.Global.Region, *cert.Id); err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to delete certificate %q: %w", *cert.Id, err)
		}
		ctrl.LoggerFrom(ctx).Info("Deleted certificate", "id", *cert.Id, "name", *cert.Name)
	}

	if controllerutil.RemoveFinalizer(ingressClass, finalizerName) {
		err = r.Client.Update(ctx, ingressClass)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("failed to remove finalizer from IngressClass: %w", err)
		}
		ctrl.LoggerFrom(ctx).Info("Removed finalizer")
	}

	return ctrl.Result{}, nil
}

func (r *IngressClassReconciler) wipeIngressStatus(ctx context.Context, ingressClass *networkingv1.IngressClass) error {
	ingresses, err := r.getIngressesForIngressClass(ctx, ingressClass)
	if err != nil {
		return err
	}

	for i := range ingresses {
		ingress := &ingresses[i]
		before := ingress.DeepCopy()

		ingress.Status.LoadBalancer.Ingress = []networkingv1.IngressLoadBalancerIngress{}

		if apiequality.Semantic.DeepEqual(before, ingress) {
			continue
		}
		patch := client.MergeFrom(before)
		if err := r.Client.Status().Patch(ctx, ingress, patch); err != nil {
			return fmt.Errorf("failed to patch ingress %s: %w", client.ObjectKeyFromObject(ingress), err)
		}
	}
	return nil
}

// reconcileALBResources reconciles all reconciles STACKIT resources for the ingress class.
// This includes certificates and the ALB itself.
//
// The function returns the up-to-date ALB if everything was successfully reconciled.
// If the configuration of the ingress class is invalid then (nil, nil) is returned.
func (r *IngressClassReconciler) reconcileALBResources( //nolint:gocyclo,funlen // TODO: Simplify this function.
	ctx context.Context, ingressClass *networkingv1.IngressClass,
) (*albsdk.LoadBalancer, error) {
	ingresses, err := r.getIngressesForIngressClass(ctx, ingressClass)
	if err != nil {
		return nil, fmt.Errorf("failed to get ingresses for class: %w", err)
	}

	secrets, err := r.getTLSSecretsFromIngresses(ctx, ingresses)
	if err != nil {
		return nil, fmt.Errorf("failed to get secrets for ingresses: %w", err)
	}

	services, err := r.getServicesForIngresses(ctx, ingresses)
	if err != nil {
		return nil, fmt.Errorf("failed to get services for ingresses: %w", err)
	}

	endpointSlices, err := r.getEndpointSlicesForLocalServices(ctx, services)
	if err != nil {
		return nil, fmt.Errorf("failed to get endpoint slices for local services: %w", err)
	}

	nodes := corev1.NodeList{}
	if err := r.Client.List(ctx, &nodes); err != nil {
		return nil, fmt.Errorf("failed to get nodes: %w", err)
	}

	existingALB, err := r.ALBClient.GetLoadBalancer(ctx, r.ALBConfig.Global.ProjectID, r.ALBConfig.Global.Region, spec.LoadBalancerName(ingressClass))
	if err != nil && !stackit.IsNotFound(err) {
		return nil, fmt.Errorf("failed to get load balancer: %w", err)
	}
	if stackit.IsNotFound(err) {
		existingALB = nil
	}

	tree, errs, err := spec.BuildTree(
		ingressClass,
		ingresses,
		secrets,
		services,
		nodes.Items,
		existingALB,
		endpointSlices...,
	)
	if err != nil {
		r.Recorder.Eventf(ingressClass, nil, corev1.EventTypeWarning, "InvalidIngressClass", "Reconciling",
			"The ingress class cannot be reconciled because it has an invalid configuration: %s", err.Error())
		return nil, nil
	}

	for _, err := range errs {
		err.RecordEvent(ingressClass, r.Recorder)
	}

	// ingressClassCertificates contains all certificates that belong to the reconciled ingress class.
	// Certificates that are created in this function are to be added to this slice.
	ingressClassCertificates, err := r.getCertificatesForIngressClass(ctx, ingressClass)
	if err != nil {
		return nil, err
	}

	missingCertificates := tree.GetMissingCertificates(ingressClassCertificates)
	for fingerprint, c := range missingCertificates {
		labels := map[string]string{
			spec.LabelIngressClassUID: string(ingressClass.UID),
		}

		createCertificatePayload := &certsdk.CreateCertificatePayload{
			Name:       new("k8s-ingress-" + string(ingressClass.UID)),
			ProjectId:  &r.ALBConfig.Global.ProjectID,
			PrivateKey: new(c.PrivateKey),
			PublicKey:  new(c.PublicKey),
			Labels:     new(spec.MergeExtraLabels(labels, r.ALBConfig.ApplicationLoadBalancer.ExtraLabels)),
		}
		response, err := r.CertificateClient.CreateCertificate(ctx, r.ALBConfig.Global.ProjectID, r.ALBConfig.Global.Region, createCertificatePayload)
		if err != nil {
			// TODO: Gracefully deal with errors
			return nil, fmt.Errorf("failed to create certificate: %w", err)
		}
		ctrl.LoggerFrom(ctx).Info("Created certificate", "id", response.Id, "fingerprint", fingerprint)
		ingressClassCertificates = append(ingressClassCertificates, *response)
	}

	certIDMap := map[spec.CertificateFingerprint]string{}
	// duplicateCerts contains all certificates that are duplicates of others (in certIDMap) by fingerprint.
	// Because they might still be used by the ALB they must only be removed after the ALB was updated.
	// Which certificate is a duplicate and which is "original" depends on the order in ingressClassCertificates.
	duplicateCerts := []string{}
	for _, cert := range ingressClassCertificates {
		if cert.Id == nil || cert.Data == nil || cert.Data.FingerprintSha256 == nil {
			continue
		}
		if _, exists := certIDMap[spec.CertificateFingerprint(*cert.Data.FingerprintSha256)]; exists {
			duplicateCerts = append(duplicateCerts, *cert.Id)
			continue
		}
		certIDMap[spec.CertificateFingerprint(*cert.Data.FingerprintSha256)] = *cert.Id
	}

	alb := existingALB
	if existingALB == nil {
		create := tree.ToCreatePayload(
			certIDMap,
			r.ALBConfig.ApplicationLoadBalancer.NetworkID,
			r.ALBConfig.Global.Region,
			r.ALBConfig.ApplicationLoadBalancer.ExtraLabels,
		)
		alb, err = r.ALBClient.CreateLoadBalancer(ctx, r.ALBConfig.Global.ProjectID, r.ALBConfig.Global.Region, create)
		if err != nil {
			return nil, fmt.Errorf("failed to create load balancer: %w", err)
		}
		ctrl.LoggerFrom(ctx).Info("Created application load balancer", "name", create.Name, "version", *alb.Version)
	} else {
		update := tree.ToUpdatePayload(
			certIDMap,
			r.ALBConfig.ApplicationLoadBalancer.NetworkID,
			r.ALBConfig.Global.Region,
			r.ALBConfig.ApplicationLoadBalancer.ExtraLabels,
		)
		if diff.UpdateNeeded(existingALB, update) {
			alb, err = r.ALBClient.UpdateLoadBalancer(ctx, r.ALBConfig.Global.ProjectID, r.ALBConfig.Global.Region, *update.Name, update)
			if err != nil {
				return nil, fmt.Errorf("failed to update load balancer: %w", err)
			}
			ctrl.LoggerFrom(ctx).Info("Updated application load balancer", "name", update.Name, "version", *alb.Version)
		}
	}

	for _, cert := range duplicateCerts {
		if err := r.CertificateClient.DeleteCertificate(ctx, r.ALBConfig.Global.ProjectID, r.ALBConfig.Global.Region, cert); err != nil {
			// TODO: fail gracefully
			return nil, fmt.Errorf("failed to delete duplicate certificate %q: %w", cert, err)
		}
		ctrl.LoggerFrom(ctx).Info("Deleted duplicate certificate", "id", cert)
	}

	unused := tree.GetUnusedCertificates(certIDMap)
	for fingerprint, id := range unused {
		if err := r.CertificateClient.DeleteCertificate(ctx, r.ALBConfig.Global.ProjectID, r.ALBConfig.Global.Region, id); err != nil {
			// TODO: fail gracefully
			return nil, fmt.Errorf("failed to delete unused certificate %q: %w", id, err)
		}
		ctrl.LoggerFrom(ctx).Info("Deleted unused certificate", "id", id, "fingerprint", fingerprint)
	}

	return alb, nil
}

// getServicesForIngresses returns all services that are referenced anywhere in any of the ingresses.
// It ignores services that are not found.
// TODO: Support resource backends (that reference services).
func (r *IngressClassReconciler) getServicesForIngresses(ctx context.Context, ingresses []networkingv1.Ingress) ([]corev1.Service, error) {
	// TODO: This and the next function can be generalized with a NamespacedReferenceList function.
	// Possibly with a callback function for the indexes. Should return a map indexed with types.NamespacedName.
	services := []corev1.Service{}
	for i := range ingresses {
		ingress := ingresses[i]
		for ruleIndex, rule := range ingress.Spec.Rules {
			if rule.HTTP == nil {
				continue
			}
			for pathIndex, path := range rule.HTTP.Paths {
				if path.Backend.Service == nil || path.Backend.Service.Name == "" {
					continue
				}
				service := corev1.Service{}
				err := r.Client.Get(ctx, types.NamespacedName{Namespace: ingress.Namespace, Name: path.Backend.Service.Name}, &service)
				if client.IgnoreNotFound(err) != nil {
					return nil, fmt.Errorf(
						"failed to get service %s referenced in ingress %s at rule %d and path %d (zero-indexed): %w",
						types.NamespacedName{Namespace: ingress.Namespace, Name: path.Backend.Service.Name},
						client.ObjectKeyFromObject(&ingress),
						ruleIndex, pathIndex, err,
					)
				}
				if !apierrors.IsNotFound(err) {
					services = append(services, service)
				}
			}
		}
		if ingress.Spec.DefaultBackend == nil || ingress.Spec.DefaultBackend.Service == nil || ingress.Spec.DefaultBackend.Service.Name == "" {
			continue
		}
		service := corev1.Service{}
		err := r.Client.Get(ctx, types.NamespacedName{Namespace: ingress.Namespace, Name: ingress.Spec.DefaultBackend.Service.Name}, &service)
		if client.IgnoreNotFound(err) != nil {
			return nil, fmt.Errorf(
				"failed to get service %s referenced in the default backend of ingress %s: %w",
				types.NamespacedName{Namespace: ingress.Namespace, Name: ingress.Spec.DefaultBackend.Service.Name},
				client.ObjectKeyFromObject(&ingress),
				err,
			)
		}
		if !apierrors.IsNotFound(err) {
			services = append(services, service)
		}
	}
	return services, nil
}

func (r *IngressClassReconciler) getEndpointSlicesForLocalServices(
	ctx context.Context,
	services []corev1.Service,
) ([]discoveryv1.EndpointSlice, error) {
	seen := map[types.NamespacedName]struct{}{}
	var slicesOut []discoveryv1.EndpointSlice

	for i := range services {
		svc := &services[i]
		if svc.Spec.ExternalTrafficPolicy != corev1.ServiceExternalTrafficPolicyLocal {
			continue
		}
		key := client.ObjectKeyFromObject(svc)
		if _, done := seen[key]; done {
			continue
		}
		seen[key] = struct{}{}

		list := discoveryv1.EndpointSliceList{}
		if err := r.Client.List(
			ctx,
			&list,
			client.InNamespace(svc.Namespace),
			client.MatchingLabels{discoveryv1.LabelServiceName: svc.Name},
		); err != nil {
			return nil, fmt.Errorf("list endpoint slices for service %s: %w", key, err)
		}
		slicesOut = append(slicesOut, list.Items...)
	}

	return slicesOut, nil
}

func (r *IngressClassReconciler) getTLSSecretsFromIngresses(ctx context.Context, ingresses []networkingv1.Ingress) ([]corev1.Secret, error) {
	secrets := []corev1.Secret{}
	for i := range ingresses {
		ingress := ingresses[i]
		for tlsIndex, tls := range ingress.Spec.TLS {
			secret := corev1.Secret{}
			err := r.Client.Get(ctx, types.NamespacedName{Namespace: ingress.Namespace, Name: tls.SecretName}, &secret)
			if client.IgnoreNotFound(err) != nil {
				return nil, fmt.Errorf(
					"failed to get secret %s referenced in the ingress %s at position %d: %w",
					types.NamespacedName{Namespace: ingress.Namespace, Name: tls.SecretName},
					client.ObjectKeyFromObject(&ingress),
					tlsIndex, err,
				)
			}
			if !apierrors.IsNotFound(err) {
				secrets = append(secrets, secret)
			}
		}
	}
	return secrets, nil
}

// getCertificatesForIngressClass returns all certificates matching the ingress class via label.
func (r *IngressClassReconciler) getCertificatesForIngressClass(
	ctx context.Context, ingressClass *networkingv1.IngressClass,
) ([]certsdk.GetCertificateResponse, error) {
	projectCertificates, err := r.CertificateClient.ListCertificate(ctx, r.ALBConfig.Global.ProjectID, r.ALBConfig.Global.Region)
	if err != nil {
		return nil, fmt.Errorf("failed to list certificates: %w", err)
	}

	ingressClassCertificates := []certsdk.GetCertificateResponse{}
	for _, cert := range projectCertificates {
		if cert.Labels != nil && (*cert.Labels)[spec.LabelIngressClassUID] == string(ingressClass.UID) {
			ingressClassCertificates = append(ingressClassCertificates, cert)
		}
	}

	return ingressClassCertificates, nil
}
