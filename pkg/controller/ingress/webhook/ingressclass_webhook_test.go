package webhook_test

import (
	"context"
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admission/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress"
	"github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress/spec"
	ingresswebhook "github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress/webhook"
)

var _ = Describe("IngressClassValidator", func() {
	const (
		testClassName       = "test-class"
		managedController   = ingress.ControllerName
		unmanagedController = "k8s.io/ingress-nginx"
	)

	newValidator := func(ephemeralIP string) *ingresswebhook.IngressClassValidator {
		builder := fake.NewClientBuilder().WithScheme(testScheme)
		if ephemeralIP != "" {
			builder = builder.WithObjects(&networkingv1.Ingress{
				ObjectMeta: metav1.ObjectMeta{Name: "dummy-ingress", Namespace: "default"},
				Spec: networkingv1.IngressSpec{
					IngressClassName: new(testClassName),
				},
				Status: networkingv1.IngressStatus{
					LoadBalancer: networkingv1.IngressLoadBalancerStatus{
						Ingress: []networkingv1.IngressLoadBalancerIngress{{IP: ephemeralIP}},
					},
				},
			})
		}
		return &ingresswebhook.IngressClassValidator{
			Client:  builder.Build(),
			Decoder: admission.NewDecoder(testScheme),
		}
	}

	handle := func(
		v *ingresswebhook.IngressClassValidator,
		operation admissionv1.Operation,
		controller string,
		oldAnnotations, newAnnotations map[string]string,
	) admission.Response {
		newClass := &networkingv1.IngressClass{
			ObjectMeta: metav1.ObjectMeta{Name: testClassName, Annotations: newAnnotations},
			Spec:       networkingv1.IngressClassSpec{Controller: controller},
		}
		rawNew, err := json.Marshal(newClass)
		Expect(err).ToNot(HaveOccurred())

		req := admission.Request{
			AdmissionRequest: admissionv1.AdmissionRequest{
				Operation: operation,
				Object:    runtime.RawExtension{Raw: rawNew},
			},
		}
		if operation == admissionv1.Update {
			oldClass := &networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{Name: testClassName, Annotations: oldAnnotations},
				Spec:       networkingv1.IngressClassSpec{Controller: controller},
			}
			rawOld, err := json.Marshal(oldClass)
			Expect(err).ToNot(HaveOccurred())
			req.OldObject = runtime.RawExtension{Raw: rawOld}
		}
		return v.Handle(context.Background(), req)
	}

	DescribeTable("Create",
		func(controller string, annotations map[string]string, expectAllowed bool) {
			res := handle(newValidator(""), admissionv1.Create, controller, nil, annotations)
			Expect(res.Allowed).To(Equal(expectAllowed),
				"unexpected result, message: %s", resultMessage(res))
		},
		Entry("valid IngressClass", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationPlanID:      "p10",
			spec.AnnotationHTTPPort:    "80",
		}, true),
		Entry("unmanaged controller - allowed even with invalid values",
			unmanagedController, map[string]string{spec.AnnotationPlanID: "invalid-plan"}, true),
		Entry("missing network-mode - denied", managedController, map[string]string{
			spec.AnnotationPlanID: "p10",
		}, false),
		Entry("invalid network-mode - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: "LoadBalancer",
		}, false),
		Entry("invalid IP address - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationExternalIP:  "not-an-ip-address",
		}, false),
		Entry("IPv6 address - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationExternalIP:  "2001:db8::1",
		}, false),
		Entry("valid IPv4 - allowed", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationExternalIP:  "1.2.3.4",
		}, true),
		Entry("invalid plan-id - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationPlanID:      "p100",
		}, false),
		Entry("invalid port - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationHTTPPort:    "99999",
		}, false),
		Entry("valid HTTPS port - allowed", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationHTTPSPort:   "8443",
		}, true),
		Entry("invalid HTTPS port - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationHTTPSPort:   "99999",
		}, false),
		Entry("valid allowed-source-ranges - allowed", managedController, map[string]string{
			spec.AnnotationNetworkMode:         spec.NetworkModeNodePort,
			spec.AnnotationAllowedSourceRanges: "10.0.0.0/24,192.168.0.0/16",
		}, true),
		Entry("invalid allowed-source-ranges - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode:         spec.NetworkModeNodePort,
			spec.AnnotationAllowedSourceRanges: "10.0.0.0/24,not-a-cidr",
		}, false),
		Entry("duplicate allowed-source-ranges - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode:         spec.NetworkModeNodePort,
			spec.AnnotationAllowedSourceRanges: "10.0.0.0/24,10.0.0.0/24",
		}, false),
		Entry("invalid internal (bool) - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationInternal:    "maybe",
		}, false),
		Entry("valid access-logs (bool) - allowed", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationAccessLogs:  "true",
		}, true),
		Entry("invalid access-logs (bool) - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationAccessLogs:  "maybe",
		}, false),
		Entry("valid target-pool-tls-enabled - allowed", managedController, map[string]string{
			spec.AnnotationNetworkMode:          spec.NetworkModeNodePort,
			spec.AnnotationTargetPoolTLSEnabled: "true",
		}, true),
		Entry("invalid target-pool-tls-enabled - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode:          spec.NetworkModeNodePort,
			spec.AnnotationTargetPoolTLSEnabled: "maybe",
		}, false),
		Entry("valid target-pool-tls-skip-certificate-validation - allowed", managedController, map[string]string{
			spec.AnnotationNetworkMode:                            spec.NetworkModeNodePort,
			spec.AnnotationTargetPoolTLSSkipCertificateValidation: "true",
		}, true),
		Entry("invalid target-pool-tls-skip-certificate-validation - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode:                            spec.NetworkModeNodePort,
			spec.AnnotationTargetPoolTLSSkipCertificateValidation: "maybe",
		}, false),
		Entry("valid https-only - allowed", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationHTTPSOnly:   "true",
		}, true),
		Entry("invalid https-only - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationHTTPSOnly:   "maybe",
		}, false),
		Entry("valid websocket - allowed", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationWebSocket:   "true",
		}, true),
		Entry("invalid websocket - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationWebSocket:   "maybe",
		}, false),
		Entry("valid WAF name - allowed", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationWAFName:     "my-waf",
		}, true),
		Entry("valid WAF name (single char) - allowed", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationWAFName:     "a",
		}, true),
		Entry("invalid WAF name (uppercase) - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationWAFName:     "My-WAF",
		}, false),
		Entry("invalid WAF name (leading hyphen) - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationWAFName:     "-my-waf",
		}, false),
		Entry("invalid WAF name (trailing hyphen) - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationWAFName:     "my-waf-",
		}, false),
		Entry("invalid WAF name (underscore) - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationWAFName:     "my_waf_name",
		}, false),
		Entry("invalid WAF name (too long) - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationWAFName:     "a123456789012345678901234567890123456789012345678901234567890123",
		}, false),
		Entry("disallowed Ingress annotation (priority) on IngressClass - denied", managedController, map[string]string{
			spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
			spec.AnnotationPriority:    "10",
		}, false),
	)

	DescribeTable("Update",
		func(oldAnn, newAnn map[string]string, ephemeralIP string, expectAllowed bool) {
			res := handle(newValidator(ephemeralIP), admissionv1.Update, managedController, oldAnn, newAnn)
			Expect(res.Allowed).To(Equal(expectAllowed),
				"unexpected result, message: %s", resultMessage(res))
		},
		Entry("keep same static IP - allowed",
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationExternalIP:  "1.2.3.4",
			},
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationExternalIP:  "1.2.3.4",
			}, "", true),
		Entry("change existing static IP - denied",
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationExternalIP:  "1.2.3.4",
			},
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationExternalIP:  "5.6.7.8",
			}, "", false),
		Entry("promote ephemeral to static (match) - allowed",
			map[string]string{spec.AnnotationNetworkMode: spec.NetworkModeNodePort},
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationExternalIP:  "9.9.9.9",
			}, "9.9.9.9", true),
		Entry("promote ephemeral to static (mismatch) - denied",
			map[string]string{spec.AnnotationNetworkMode: spec.NetworkModeNodePort},
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationExternalIP:  "8.8.8.8",
			}, "9.9.9.9", false),
		Entry("promote ephemeral to static (no IP assigned) - denied",
			map[string]string{spec.AnnotationNetworkMode: spec.NetworkModeNodePort},
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationExternalIP:  "8.8.8.8",
			}, "", false),
		Entry("change internal annotation - denied",
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationInternal:    "true",
			},
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationInternal:    "false",
			}, "", false),
		Entry("keep internal annotation - allowed",
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationInternal:    "true",
			},
			map[string]string{
				spec.AnnotationNetworkMode: spec.NetworkModeNodePort,
				spec.AnnotationInternal:    "true",
			}, "", true),
	)
})
