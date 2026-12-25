// Package webhook provides validating admission webhooks for STACKIT ALB Ingress and IngressClass resources.
package webhook

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"

	admissionv1 "k8s.io/api/admission/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress"
	"github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress/spec"
)

// wafNameRegex validates the WAF name annotation.
// The name must start and end with a lowercase alphanumeric character,
// contain only lowercase alphanumeric characters or hyphens, and be
// between 1 and 63 characters long.
var wafNameRegex = regexp.MustCompile(`^[0-9a-z](?:(?:[0-9a-z]|-){0,61}[0-9a-z])?$`)

// IngressValidator is a validating admission webhook for Ingress resources.
// It only validates ingresses that reference an IngressClass managed by the STACKIT ALB controller.
type IngressValidator struct {
	Client  client.Reader
	Decoder admission.Decoder
}

// Handle routes the admission request based on the operation type.
//
//nolint:gocritic // admission.Request is passed by value to satisfy the admission.Handler interface
func (v *IngressValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	switch req.Operation {
	case admissionv1.Create, admissionv1.Update:
		return v.validate(ctx, req)
	default:
		return admission.Allowed("unhandled operation allowed")
	}
}

//nolint:gocritic // admission.Request is passed by value to match the interface convention
func (v *IngressValidator) validate(ctx context.Context, req admission.Request) admission.Response {
	ing := &networkingv1.Ingress{}
	if err := v.Decoder.Decode(req, ing); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}

	if ing.Spec.IngressClassName == nil {
		return admission.Allowed("no ingress class specified; ignoring")
	}

	ingressClass := &networkingv1.IngressClass{}
	err := v.Client.Get(ctx, client.ObjectKey{Name: *ing.Spec.IngressClassName}, ingressClass)
	if err != nil && !apierrors.IsNotFound(err) {
		return admission.Errored(http.StatusInternalServerError, err)
	}
	if err == nil && ingressClass.Spec.Controller != ingress.ControllerName {
		return admission.Allowed("ingress managed by a different controller; allowing")
	}
	if apierrors.IsNotFound(err) {
		ingressClass = nil
	}

	if ing.Spec.DefaultBackend != nil {
		return admission.Denied("spec.defaultBackend is not supported by the STACKIT ALB controller")
	}

	if err := validateIngressAnnotations(ing, ingressClass); err != nil {
		return admission.Denied(err.Error())
	}

	if err := v.validateTargetPoolLimit(ctx, ing); err != nil {
		return admission.Denied(err.Error())
	}

	return admission.Allowed("validation passed")
}

// validateIngressAnnotations checks formatting, allowed values, and basic constraints
// for annotations that may be set on an Ingress managed by the STACKIT ALB controller.
//
//nolint:gocyclo // Straightforward sequence of independent annotation checks.
func validateIngressAnnotations(ing *networkingv1.Ingress, ingressClass *networkingv1.IngressClass) error {
	disallowedAnnotations := []string{
		spec.AnnotationNetworkMode,
		spec.AnnotationExternalIP,
		spec.AnnotationInternal,
		spec.AnnotationPlanID,
		spec.AnnotationWAFName,
		spec.AnnotationAllowedSourceRanges,
		spec.AnnotationAccessLogs,
	}
	for _, ann := range disallowedAnnotations {
		if _, ok := ing.Annotations[ann]; ok {
			return fmt.Errorf("annotation %q is not supported on Ingress; set it on the IngressClass instead", ann)
		}
	}

	boolAnnotations := []string{
		spec.AnnotationTargetPoolTLSEnabled,
		spec.AnnotationTargetPoolTLSSkipCertificateValidation,
		spec.AnnotationHTTPSOnly,
		spec.AnnotationWebSocket,
	}
	for _, ann := range boolAnnotations {
		if val, ok := ing.Annotations[ann]; ok {
			if _, err := strconv.ParseBool(val); err != nil {
				return fmt.Errorf("annotation %q must be a valid boolean: %w", ann, err)
			}
		}
	}

	if val, ok := ing.Annotations[spec.AnnotationPriority]; ok {
		if _, err := strconv.Atoi(val); err != nil {
			return fmt.Errorf("annotation %q must be a valid integer: %w", spec.AnnotationPriority, err)
		}
	}

	for _, ann := range []string{spec.AnnotationHTTPPort, spec.AnnotationHTTPSPort} {
		if val, ok := ing.Annotations[ann]; ok {
			port, err := strconv.Atoi(val)
			if err != nil || port < 1 || port > 65535 {
				return fmt.Errorf("annotation %q must be a valid port number between 1 and 65535", ann)
			}
		}
	}

	objects := []client.Object{ing}
	if ingressClass != nil {
		objects = append(objects, ingressClass)
	}
	httpsOnly, _ := spec.GetAnnotation(spec.AnnotationHTTPSOnly, false, objects...)
	if httpsOnly && len(ing.Spec.TLS) == 0 {
		return fmt.Errorf("ingress is HTTPS-only (%q is true) but has no TLS certificates configured in spec.tls",
			spec.AnnotationHTTPSOnly)
	}

	return nil
}

// validateTargetPoolLimit ensures that the total number of HTTP paths (target pools)
// across all Ingresses referencing the same IngressClass does not exceed spec.LimitTargetPools.
func (v *IngressValidator) validateTargetPoolLimit(ctx context.Context, ing *networkingv1.Ingress) error {
	totalPaths := countIngressPaths(ing)

	ingressList := &networkingv1.IngressList{}
	if err := v.Client.List(ctx, ingressList); err != nil {
		return fmt.Errorf("failed to list ingresses to check target pool limit: %w", err)
	}

	for i := range ingressList.Items {
		other := &ingressList.Items[i]
		if other.Spec.IngressClassName == nil || *other.Spec.IngressClassName != *ing.Spec.IngressClassName {
			continue
		}
		if other.Namespace == ing.Namespace && other.Name == ing.Name {
			continue
		}
		totalPaths += countIngressPaths(other)
	}

	if totalPaths > spec.LimitTargetPools {
		return fmt.Errorf("target pool limit of %d exceeded for IngressClass %q (total paths: %d)",
			spec.LimitTargetPools, *ing.Spec.IngressClassName, totalPaths)
	}

	return nil
}

func countIngressPaths(ing *networkingv1.Ingress) int {
	count := 0
	for _, rule := range ing.Spec.Rules {
		if rule.HTTP == nil {
			continue
		}
		count += len(rule.HTTP.Paths)
	}
	return count
}
