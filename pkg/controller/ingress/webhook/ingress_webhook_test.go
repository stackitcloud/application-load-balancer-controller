package webhook_test

import (
	"context"
	"encoding/json"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admission/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress"
	"github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress/spec"
	ingresswebhook "github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress/webhook"
)

var _ = Describe("IngressValidator", func() {
	const (
		managedClass     = "stackit-alb"
		unmanagedClass   = "nginx"
		nonExistentClass = "does-not-exist-yet"
	)

	var (
		validator *ingresswebhook.IngressValidator
	)

	newValidatorWithObjects := func(objs ...client.Object) *ingresswebhook.IngressValidator {
		managed := &networkingv1.IngressClass{
			ObjectMeta: metav1.ObjectMeta{Name: managedClass},
			Spec:       networkingv1.IngressClassSpec{Controller: ingress.ControllerName},
		}
		unmanaged := &networkingv1.IngressClass{
			ObjectMeta: metav1.ObjectMeta{Name: unmanagedClass},
			Spec:       networkingv1.IngressClassSpec{Controller: "k8s.io/ingress-nginx"},
		}
		allObjs := append([]client.Object{managed, unmanaged}, objs...)
		c := fake.NewClientBuilder().WithScheme(testScheme).WithObjects(allObjs...).Build()
		return &ingresswebhook.IngressValidator{
			Client:  c,
			Decoder: admission.NewDecoder(testScheme),
		}
	}

	BeforeEach(func() {
		validator = newValidatorWithObjects()
	})

	handleIngress := func(v *ingresswebhook.IngressValidator, operation admissionv1.Operation, ing *networkingv1.Ingress) admission.Response {
		raw, err := json.Marshal(ing)
		Expect(err).ToNot(HaveOccurred())

		req := admission.Request{
			AdmissionRequest: admissionv1.AdmissionRequest{
				Operation: operation,
				Object:    runtime.RawExtension{Raw: raw},
			},
		}
		if operation == admissionv1.Update {
			req.OldObject = runtime.RawExtension{Raw: raw}
		}

		return v.Handle(context.Background(), req)
	}

	DescribeTable("Handle annotations",
		func(operation admissionv1.Operation, className *string, annotations map[string]string, tls []networkingv1.IngressTLS, expectAllowed bool) {
			ing := &networkingv1.Ingress{
				TypeMeta: metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "Ingress"},
				ObjectMeta: metav1.ObjectMeta{
					Name:        "test-ingress",
					Namespace:   "default",
					Annotations: annotations,
				},
				Spec: networkingv1.IngressSpec{
					IngressClassName: className,
					TLS:              tls,
				},
			}

			res := handleIngress(validator, operation, ing)
			Expect(res.Allowed).To(Equal(expectAllowed),
				"unexpected result, message: %s", resultMessage(res))
		},
		Entry("valid ingress (create)", admissionv1.Create, new(managedClass),
			map[string]string{
				spec.AnnotationHTTPSOnly: "true",
				spec.AnnotationPriority:  "100",
			},
			[]networkingv1.IngressTLS{{SecretName: "my-tls"}},
			true),
		Entry("valid ingress (update)", admissionv1.Update, new(managedClass),
			map[string]string{
				spec.AnnotationHTTPSOnly: "false",
			}, nil, true),
		Entry("no ingress class - allowed", admissionv1.Create, nil,
			map[string]string{spec.AnnotationHTTPSOnly: "not-a-bool"}, nil, true),
		Entry("unmanaged ingress class - allowed", admissionv1.Create, new(unmanagedClass),
			map[string]string{spec.AnnotationHTTPSOnly: "not-a-bool"}, nil, true),
		Entry("non-existent ingress class with valid annotations - allowed", admissionv1.Create, new(nonExistentClass),
			map[string]string{spec.AnnotationPriority: "10"}, nil, true),
		Entry("non-existent ingress class with invalid annotations - denied", admissionv1.Create, new(nonExistentClass),
			map[string]string{spec.AnnotationPriority: "not-an-int"}, nil, false),
		Entry("https-only true without TLS - denied", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationHTTPSOnly: "true"}, nil, false),
		Entry("invalid boolean (https-only)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationHTTPSOnly: "not-a-bool"}, nil, false),
		Entry("invalid boolean (websocket)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationWebSocket: "yes"}, nil, false),
		Entry("valid boolean (websocket)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationWebSocket: "true"}, nil, true),
		Entry("invalid boolean (tls-enabled)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationTargetPoolTLSEnabled: "on"}, nil, false),
		Entry("valid boolean (tls-enabled)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationTargetPoolTLSEnabled: "true"}, nil, true),
		Entry("invalid boolean (tls-skip)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationTargetPoolTLSSkipCertificateValidation: "on"}, nil, false),
		Entry("valid boolean (tls-skip)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationTargetPoolTLSSkipCertificateValidation: "false"}, nil, true),
		Entry("invalid integer (priority)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationPriority: "high"}, nil, false),
		Entry("valid HTTP port", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationHTTPPort: "8080"}, nil, true),
		Entry("invalid HTTP port (out of range)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationHTTPPort: "70000"}, nil, false),
		Entry("invalid HTTP port (zero)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationHTTPPort: "0"}, nil, false),
		Entry("invalid HTTP port (not a number)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationHTTPPort: "abc"}, nil, false),
		Entry("valid HTTPS port", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationHTTPSPort: "8443"}, nil, true),
		Entry("invalid HTTPS port (out of range)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationHTTPSPort: "70000"}, nil, false),
		Entry("invalid HTTPS port (not a number)", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationHTTPSPort: "abc"}, nil, false),
		Entry("disallowed IngressClass annotation (waf-name) on Ingress - denied", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationWAFName: "my-valid-waf-123"}, nil, false),
		Entry("disallowed IngressClass annotation (network-mode) on Ingress - denied", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationNetworkMode: spec.NetworkModeNodePort}, nil, false),
		Entry("disallowed IngressClass annotation (external-address) on Ingress - denied", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationExternalIP: "1.2.3.4"}, nil, false),
		Entry("disallowed IngressClass annotation (internal-alb) on Ingress - denied", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationInternal: "true"}, nil, false),
		Entry("disallowed IngressClass annotation (plan-id) on Ingress - denied", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationPlanID: "p10"}, nil, false),
		Entry("disallowed IngressClass annotation (allowed-source-ranges) on Ingress - denied", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationAllowedSourceRanges: "10.0.0.0/24"}, nil, false),
		Entry("disallowed IngressClass annotation (access-logs) on Ingress - denied", admissionv1.Create, new(managedClass),
			map[string]string{spec.AnnotationAccessLogs: "true"}, nil, false),
	)

	Context("https-only inherited from IngressClass", func() {
		var httpsOnlyValidator *ingresswebhook.IngressValidator

		BeforeEach(func() {
			httpsOnlyClass := &networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Name: "https-only-class",
					Annotations: map[string]string{
						spec.AnnotationHTTPSOnly: "true",
					},
				},
				Spec: networkingv1.IngressClassSpec{Controller: ingress.ControllerName},
			}
			httpsOnlyValidator = newValidatorWithObjects(httpsOnlyClass)
		})

		It("denies Ingress without TLS when IngressClass has https-only=true", func() {
			ing := &networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "test-ing", Namespace: "default"},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new("https-only-class"),
				},
			}
			res := handleIngress(httpsOnlyValidator, admissionv1.Create, ing)
			Expect(res.Allowed).To(BeFalse())
		})

		It("allows Ingress without TLS when Ingress overrides https-only=false", func() {
			ing := &networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-ing",
					Namespace: "default",
					Annotations: map[string]string{
						spec.AnnotationHTTPSOnly: "false",
					},
				},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new("https-only-class"),
				},
			}
			res := handleIngress(httpsOnlyValidator, admissionv1.Create, ing)
			Expect(res.Allowed).To(BeTrue())
		})
	})

	Context("defaultBackend validation", func() {
		It("denies Ingress with defaultBackend set", func() {
			ing := &networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "test-ing", Namespace: "default"},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new(managedClass),
					DefaultBackend: &networkingv1.IngressBackend{
						Service: &networkingv1.IngressServiceBackend{
							Name: "default-svc",
							Port: networkingv1.ServiceBackendPort{Number: 80},
						},
					},
				},
			}
			res := handleIngress(validator, admissionv1.Create, ing)
			Expect(res.Allowed).To(BeFalse())
			Expect(resultMessage(res)).To(ContainSubstring("defaultBackend"))
		})

		It("allows unmanaged Ingress with defaultBackend set", func() {
			ing := &networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "test-ing", Namespace: "default"},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new(unmanagedClass),
					DefaultBackend: &networkingv1.IngressBackend{
						Service: &networkingv1.IngressServiceBackend{
							Name: "default-svc",
							Port: networkingv1.ServiceBackendPort{Number: 80},
						},
					},
				},
			}
			res := handleIngress(validator, admissionv1.Create, ing)
			Expect(res.Allowed).To(BeTrue())
		})
	})

	Context("non-existent k8s references", func() {
		It("allows Ingress referencing Services and TLS Secrets that do not exist yet", func() {
			ing := &networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "test-ing", Namespace: "default"},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new(managedClass),
					TLS: []networkingv1.IngressTLS{
						{SecretName: "non-existent-secret"},
					},
					Rules: []networkingv1.IngressRule{
						{
							Host: "example.com",
							IngressRuleValue: networkingv1.IngressRuleValue{
								HTTP: &networkingv1.HTTPIngressRuleValue{
									Paths: []networkingv1.HTTPIngressPath{
										{
											Path:     "/",
											PathType: new(networkingv1.PathTypePrefix),
											Backend: networkingv1.IngressBackend{
												Service: &networkingv1.IngressServiceBackend{
													Name: "non-existent-service",
													Port: networkingv1.ServiceBackendPort{Number: 80},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			}
			res := handleIngress(validator, admissionv1.Create, ing)
			Expect(res.Allowed).To(BeTrue())
		})
	})

	Context("Target pool limit validation", func() {
		makePaths := func(count int) []networkingv1.HTTPIngressPath {
			paths := make([]networkingv1.HTTPIngressPath, 0, count)
			for i := range count {
				paths = append(paths, networkingv1.HTTPIngressPath{
					Path:     fmt.Sprintf("/path-%d", i),
					PathType: new(networkingv1.PathTypeExact),
					Backend: networkingv1.IngressBackend{
						Service: &networkingv1.IngressServiceBackend{
							Name: "svc",
							Port: networkingv1.ServiceBackendPort{Number: 80},
						},
					},
				})
			}
			return paths
		}

		It("allows single Ingress with up to LimitTargetPools (20) paths", func() {
			ing := &networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "ing-20", Namespace: "default"},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new(managedClass),
					Rules: []networkingv1.IngressRule{
						{
							Host: "example.com",
							IngressRuleValue: networkingv1.IngressRuleValue{
								HTTP: &networkingv1.HTTPIngressRuleValue{
									Paths: makePaths(spec.LimitTargetPools),
								},
							},
						},
					},
				},
			}
			res := handleIngress(validator, admissionv1.Create, ing)
			Expect(res.Allowed).To(BeTrue())
		})

		It("denies single Ingress exceeding LimitTargetPools (21 paths)", func() {
			ing := &networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "ing-21", Namespace: "default"},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new(managedClass),
					Rules: []networkingv1.IngressRule{
						{
							Host: "example.com",
							IngressRuleValue: networkingv1.IngressRuleValue{
								HTTP: &networkingv1.HTTPIngressRuleValue{
									Paths: makePaths(spec.LimitTargetPools + 1),
								},
							},
						},
					},
				},
			}
			res := handleIngress(validator, admissionv1.Create, ing)
			Expect(res.Allowed).To(BeFalse())
			Expect(resultMessage(res)).To(ContainSubstring("target pool limit"))
		})

		It("denies new Ingress when combined paths across IngressClass exceed LimitTargetPools", func() {
			existing := &networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "existing-ing", Namespace: "default"},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new(managedClass),
					Rules: []networkingv1.IngressRule{
						{
							Host: "example.com",
							IngressRuleValue: networkingv1.IngressRuleValue{
								HTTP: &networkingv1.HTTPIngressRuleValue{
									Paths: makePaths(15),
								},
							},
						},
					},
				},
			}
			v := newValidatorWithObjects(existing)

			newIng := &networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "new-ing", Namespace: "other"},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new(managedClass),
					Rules: []networkingv1.IngressRule{
						{
							Host: "example.com",
							IngressRuleValue: networkingv1.IngressRuleValue{
								HTTP: &networkingv1.HTTPIngressRuleValue{
									Paths: makePaths(6),
								},
							},
						},
					},
				},
			}
			res := handleIngress(v, admissionv1.Create, newIng)
			Expect(res.Allowed).To(BeFalse())
			Expect(resultMessage(res)).To(ContainSubstring("target pool limit"))
		})

		It("allows updating an existing Ingress without double-counting its own paths", func() {
			existing := &networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "existing-ing", Namespace: "default"},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new(managedClass),
					Rules: []networkingv1.IngressRule{
						{
							Host: "example.com",
							IngressRuleValue: networkingv1.IngressRuleValue{
								HTTP: &networkingv1.HTTPIngressRuleValue{
									Paths: makePaths(15),
								},
							},
						},
					},
				},
			}
			v := newValidatorWithObjects(existing)

			updated := existing.DeepCopy()
			updated.Spec.Rules[0].HTTP.Paths = makePaths(spec.LimitTargetPools)

			res := handleIngress(v, admissionv1.Update, updated)
			Expect(res.Allowed).To(BeTrue())
		})
	})
})

func resultMessage(res admission.Response) string { //nolint:gocritic // admission.Response is the return type of Handle
	if res.Result == nil {
		return ""
	}
	return res.Result.Message
}
