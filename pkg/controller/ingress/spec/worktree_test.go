package spec

import (
	"fmt"
	"time"

	"github.com/google/uuid"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
	"github.com/onsi/gomega/types"
	"github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress/spec/testdata"
	stackitconfig "github.com/stackitcloud/application-load-balancer-controller/pkg/stackit/config"
	"github.com/stackitcloud/application-load-balancer-controller/pkg/testutil"
	. "github.com/stackitcloud/application-load-balancer-controller/pkg/testutil/ingress"
	. "github.com/stackitcloud/application-load-balancer-controller/pkg/testutil/service"
	"github.com/stackitcloud/stackit-sdk-go/services/alb/v2api"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

var _ = Describe("WorkTreeALB", func() {
	It("should sort rules from most to least-specific even if their priority is inversed", func() {
		tree, errs, err := BuildTree(&networkingv1.IngressClass{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					AnnotationNetworkMode: NetworkModeNodePort,
				},
			},
		}, []networkingv1.Ingress{
			Ingress(
				"default", "ingress-with-higher-priority",
				WithAnnotation(AnnotationPriority, "5"),
				WithRule("my-host.local",
					WithPath("/prefix/b", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 1337}),
					WithPath("/exact/b", new(networkingv1.PathTypeExact), "my-service", networkingv1.ServiceBackendPort{Number: 1337}),
					WithPath("/exact/b/b", new(networkingv1.PathTypeExact), "my-service", networkingv1.ServiceBackendPort{Number: 1337}),
				),
			),
			Ingress(
				"default", "ingress-with-lower-priority",
				WithAnnotation(AnnotationPriority, "4"),
				WithRule("my-host.local",
					WithPath("/prefix/a", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 1337}),
					WithPath("/exact/a", new(networkingv1.PathTypeExact), "my-service", networkingv1.ServiceBackendPort{Number: 1337}),
					WithPath("/exact/a/a", new(networkingv1.PathTypeExact), "my-service", networkingv1.ServiceBackendPort{Number: 1337}),
				),
			),
			Ingress(
				"default", "ingress-with-default-priority",
				WithRule("my-host.local",
					WithPath("/implementation-specific", new(networkingv1.PathTypeImplementationSpecific), "my-service", networkingv1.ServiceBackendPort{Number: 1337}),
				),
			),
		}, nil, []corev1.Service{
			Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 1337, 30000, corev1.ProtocolTCP)),
		}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{})
		Expect(err).NotTo(HaveOccurred())
		Expect(errs).To(BeEmpty())
		createPayload := tree.ToCreatePayload(nil, "", "", nil)
		Expect(createPayload.Listeners[0].Http.Hosts[0].Host).To(HaveValue(Equal("my-host.local")))
		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules).To(HaveLen(7))
		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[0].Path.ExactMatch).To(HaveValue(Equal("/exact/a/a")))
		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[1].Path.ExactMatch).To(HaveValue(Equal("/exact/b/b")))
		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[2].Path.ExactMatch).To(HaveValue(Equal("/exact/a")))
		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[3].Path.ExactMatch).To(HaveValue(Equal("/exact/b")))
		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[4].Path.ExactMatch).To(HaveValue(Equal("/implementation-specific")))
		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[5].Path.Prefix).To(HaveValue(Equal("/prefix/a")))
		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[6].Path.Prefix).To(HaveValue(Equal("/prefix/b")))
	})

	It("should match rules against correct node ports", func() {
		const host = "my-host.local"
		tree, errs, err := BuildTree(&networkingv1.IngressClass{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					AnnotationNetworkMode: NetworkModeNodePort,
				},
			},
		}, []networkingv1.Ingress{
			Ingress(
				"default", "ingress-to-node-port-5000", WithUID("uid-1"),
				WithRule(host, WithPath("/5000", new(networkingv1.PathTypeExact), "service-a", networkingv1.ServiceBackendPort{Number: 1337})),
			),
			Ingress(
				"default", "ingress-to-node-port-5001", WithUID("uid-2"),
				WithRule(host, WithPath("/5001", new(networkingv1.PathTypeExact), "service-a", networkingv1.ServiceBackendPort{Name: "1338"})),
			),
			Ingress(
				"default", "ingress-to-node-port-5002", WithUID("uid-3"),
				WithRule(host, WithPath("/5002", new(networkingv1.PathTypeExact), "service-a", networkingv1.ServiceBackendPort{Number: 1339})),
			),
			Ingress(
				"default", "ingress-to-node-port-5003", WithUID("uid-4"),
				WithRule(host, WithPath("/5003", new(networkingv1.PathTypeExact), "service-b", networkingv1.ServiceBackendPort{Number: 1337})),
			),
		}, nil, []corev1.Service{
			Service("default", "service-a", WithServiceType(corev1.ServiceTypeNodePort),
				WithPort("1337", 1337, 5000, corev1.ProtocolTCP),
				WithPort("1338", 1338, 5001, corev1.ProtocolTCP),
				WithPort("1339", 1339, 5002, corev1.ProtocolTCP),
			),
			Service("default", "service-b", WithServiceType(corev1.ServiceTypeNodePort),
				WithPort("1337", 1337, 5003, corev1.ProtocolTCP),
			),
		}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{})
		Expect(err).NotTo(HaveOccurred())
		Expect(errs).To(BeEmpty())

		createPayload := tree.ToCreatePayload(nil, "", "", nil)

		Expect(createPayload.Listeners[0].Http.Hosts[0].Host).To(HaveValue(Equal(host)))

		// The following assertions require that target pool are sorted by the ingress UID and path.
		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[0].Path.ExactMatch).To(HaveValue(Equal("/5000")))
		Expect(createPayload.TargetPools[0].Name).To(Equal(createPayload.Listeners[0].Http.Hosts[0].Rules[0].TargetPool))
		Expect(createPayload.TargetPools[0].TargetPort).To(HaveValue(Equal(int32(5000))))

		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[1].Path.ExactMatch).To(HaveValue(Equal("/5001")))
		Expect(createPayload.TargetPools[1].Name).To(Equal(createPayload.Listeners[0].Http.Hosts[0].Rules[1].TargetPool))
		Expect(createPayload.TargetPools[1].TargetPort).To(HaveValue(Equal(int32(5001))))

		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[2].Path.ExactMatch).To(HaveValue(Equal("/5002")))
		Expect(createPayload.TargetPools[2].Name).To(Equal(createPayload.Listeners[0].Http.Hosts[0].Rules[2].TargetPool))
		Expect(createPayload.TargetPools[2].TargetPort).To(HaveValue(Equal(int32(5002))))

		Expect(createPayload.Listeners[0].Http.Hosts[0].Rules[3].Path.ExactMatch).To(HaveValue(Equal("/5003")))
		Expect(createPayload.TargetPools[3].Name).To(Equal(createPayload.Listeners[0].Http.Hosts[0].Rules[3].TargetPool))
		Expect(createPayload.TargetPools[3].TargetPort).To(HaveValue(Equal(int32(5003))))
	})

	It("should configure target pools to probe kube-proxy health port by default", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(errs).To(BeEmpty())

		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.TargetPools).To(HaveLen(1))
		Expect(create.TargetPools[0].ActiveHealthCheck).To(Equal(&v2api.ActiveHealthCheck{
			AltPort: new(int32(10256)),
			HttpHealthChecks: &v2api.HttpHealthChecks{
				Path:       new("/healthz"),
				OkStatuses: []string{"200"},
			},
			HealthyThreshold:   new(int32(2)),
			Interval:           new("5s"),
			IntervalJitter:     new("0.5s"),
			Timeout:            new("5s"),
			UnhealthyThreshold: new(int32(2)),
		}))
	})

	It("should not set ActiveHealthCheck on target pools when explicitly disabled", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{
				HealthCheck: &stackitconfig.HealthCheck{
					UseKubeProxy: new(false),
				},
			},
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(errs).To(BeEmpty())

		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.TargetPools).To(HaveLen(1))
		Expect(create.TargetPools[0].ActiveHealthCheck).To(BeNil())
	})

	It("should not expose ingress on HTTP if configured HTTPS-only", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress",
					WithAnnotation(AnnotationHTTPSOnly, "true"), WithTLSSecret("my-cert"),
					WithRule("my-host.local", WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80})),
				),
			},
			[]corev1.Secret{
				{
					ObjectMeta: metav1.ObjectMeta{Namespace: corev1.NamespaceDefault, Name: "my-cert"},
					Type:       corev1.SecretTypeTLS,
					Data: map[string][]byte{
						corev1.TLSCertKey:       []byte(testdata.FixtureTLS1PublicKey),
						corev1.TLSPrivateKeyKey: []byte(testdata.FixtureTLS1PrivateKey),
					},
				},
			}, []corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		Expect(tree.listeners).To(And(HaveLen(1), HaveKey(BeEquivalentTo(443))))
	})

	It("should return an error when the TLS secret doesn't exist", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-with-tls-secret-reference", WithTLSSecret("doesnt-exist"), WithRule("my-host.local", WithPath(
					"/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80},
				))),
				Ingress(corev1.NamespaceDefault, "ingress-http-only", WithRule("my-host.local", WithPath(
					"/.well-known/acme-challenge", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80},
				))),
			},
			nil, []corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(ConsistOf(
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-with-tls-secret-reference"),
				"Description": Equal("TLS secret doesn't exist"),
				"FieldPath":   Equal(field.NewPath("spec", "tls").Index(0).Child("secretName")),
			}),
		))
		create := tree.ToCreatePayload(nil, "network-id", "eu01", nil)
		// HTTP rules should still work.
		Expect(create.Listeners).To(HaveLen(1))
		Expect(create.Listeners[0].Port).To(HaveValue(BeEquivalentTo(80)))
		Expect(create.Listeners[0].Http.Hosts).To(HaveLen(1))
		Expect(create.Listeners[0].Http.Hosts[0].Rules).To(HaveLen(2))
		Expect(create.Listeners[0].Http.Hosts[0].Rules[0].Path.Prefix).To(HaveValue(Equal("/.well-known/acme-challenge")))
		Expect(create.Listeners[0].Http.Hosts[0].Rules[1].Path.Prefix).To(HaveValue(Equal("/")))
	})

	It("should return an error when the TLS secret isn't of type TLS", func() {
		_, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-with-tls-secret-reference", WithTLSSecret("non-tls")),
			},
			[]corev1.Secret{
				{
					ObjectMeta: metav1.ObjectMeta{Namespace: corev1.NamespaceDefault, Name: "non-tls"},
					Type:       corev1.SecretTypeDockerConfigJson, // Not TLS
				},
			}, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(ConsistOf(
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-with-tls-secret-reference"),
				"Description": Equal("TLS secret isn't of type kubernetes.io/tls"),
				"FieldPath":   Equal(field.NewPath("spec", "tls").Index(0).Child("secretName")),
			}),
		))
	})

	It("should return an error when TLS secret parsing fails", func() {
		_, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-with-tls-secret-reference", WithTLSSecret("invalid-tls")),
			},
			[]corev1.Secret{
				{
					ObjectMeta: metav1.ObjectMeta{Namespace: corev1.NamespaceDefault, Name: "invalid-tls"},
					Type:       corev1.SecretTypeTLS,
					Data: map[string][]byte{
						corev1.TLSCertKey:       []byte("invalid cert"),
						corev1.TLSPrivateKeyKey: []byte(testdata.FixtureTLS1PrivateKey),
					},
				},
			}, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(ConsistOf(
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-with-tls-secret-reference"),
				"Description": Equal("invalid certificate: tls: failed to find any PEM data in certificate input"),
				"FieldPath":   Equal(field.NewPath("spec", "tls").Index(0).Child("secretName")),
			}),
		))
	})

	It("should process TLS secret correctly and return it as missing certificate", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-with-tls-secret-reference", WithTLSSecret("my-tls")),
			},
			[]corev1.Secret{
				{
					ObjectMeta: metav1.ObjectMeta{Namespace: corev1.NamespaceDefault, Name: "my-tls"},
					Type:       corev1.SecretTypeTLS,
					Data: map[string][]byte{
						corev1.TLSCertKey:       []byte(testdata.FixtureTLS1PublicKey),
						corev1.TLSPrivateKeyKey: []byte(testdata.FixtureTLS1PrivateKey),
					},
				},
			}, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		Expect(tree.GetMissingCertificates(nil)).To(ConsistOf(
			WorkTreeCertificate{
				PublicKey:  testdata.FixtureTLS1PublicKey,
				PrivateKey: testdata.FixtureTLS1PrivateKey,
				Ports:      map[uint16]any{443: nil},
			},
		))
	})

	It("should return unused certificates that are no longer used by the ALB", func() {
		tree, errs, err := BuildTree(&networkingv1.IngressClass{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{
					AnnotationNetworkMode: NetworkModeNodePort,
				},
			},
		}, []networkingv1.Ingress{
			Ingress(corev1.NamespaceDefault, "ingress-with-tls-secret-reference", WithTLSSecret("my-tls")),
		}, []corev1.Secret{
			{
				ObjectMeta: metav1.ObjectMeta{Namespace: corev1.NamespaceDefault, Name: "my-tls"},
				Type:       corev1.SecretTypeTLS,
				Data: map[string][]byte{
					corev1.TLSCertKey:       []byte(testdata.FixtureTLS1PublicKey),
					corev1.TLSPrivateKeyKey: []byte(testdata.FixtureTLS1PrivateKey),
				},
			},
		}, []corev1.Service{}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{})
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		Expect(tree.GetUnusedCertificates(map[CertificateFingerprint]string{
			testdata.FixtureTLS1FingerprintSHA256: "id-1",
			testdata.FixtureTLS2FingerprintSHA256: "id-2",
			testdata.FixtureTLS3FingerprintSHA256: "id-3",
		})).To(Equal(map[CertificateFingerprint]string{
			testdata.FixtureTLS2FingerprintSHA256: "id-2",
			testdata.FixtureTLS3FingerprintSHA256: "id-3",
		}))
	})

	It("should use TLS certificates only on ports that reference it", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{AnnotationNetworkMode: NetworkModeNodePort, AnnotationHTTPSOnly: "true"}},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-a", WithTLSSecret("shared-cert"), WithTLSSecret("cert-for-a"),
					WithRule("host-a.local", WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80})),
				),
				Ingress(corev1.NamespaceDefault, "ingress-b", WithTLSSecret("shared-cert"), WithTLSSecret("cert-for-b"), WithAnnotation(AnnotationHTTPSPort, "444"),
					WithRule("host-b.local", WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80})),
				),
			},
			[]corev1.Secret{
				{
					ObjectMeta: metav1.ObjectMeta{Namespace: corev1.NamespaceDefault, Name: "cert-for-a"},
					Type:       corev1.SecretTypeTLS,
					Data: map[string][]byte{
						corev1.TLSCertKey:       []byte(testdata.FixtureTLS1PublicKey),
						corev1.TLSPrivateKeyKey: []byte(testdata.FixtureTLS1PrivateKey),
					},
				},
				{
					ObjectMeta: metav1.ObjectMeta{Namespace: corev1.NamespaceDefault, Name: "cert-for-b"},
					Type:       corev1.SecretTypeTLS,
					Data: map[string][]byte{
						corev1.TLSCertKey:       []byte(testdata.FixtureTLS2PublicKey),
						corev1.TLSPrivateKeyKey: []byte(testdata.FixtureTLS2PrivateKey),
					},
				},
				{
					ObjectMeta: metav1.ObjectMeta{Namespace: corev1.NamespaceDefault, Name: "shared-cert"},
					Type:       corev1.SecretTypeTLS,
					Data: map[string][]byte{
						corev1.TLSCertKey:       []byte(testdata.FixtureTLS3PublicKey),
						corev1.TLSPrivateKeyKey: []byte(testdata.FixtureTLS3PrivateKey),
					},
				},
			}, []corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(map[CertificateFingerprint]string{
			testdata.FixtureTLS1FingerprintSHA256: "id-cert-1",
			testdata.FixtureTLS2FingerprintSHA256: "id-cert-2",
			testdata.FixtureTLS3FingerprintSHA256: "id-cert-3",
		}, "my-network", "region", nil)
		Expect(create.Listeners).To(HaveLen(2))
		Expect(create.Listeners[0].Port).To(HaveValue(BeEquivalentTo(443)))
		Expect(create.Listeners[0].Https.CertificateConfig.CertificateIds).To(ConsistOf(
			"id-cert-1",
			"id-cert-3",
		))
		Expect(create.Listeners[1].Port).To(HaveValue(BeEquivalentTo(444)))
		Expect(create.Listeners[1].Https.CertificateConfig.CertificateIds).To(ConsistOf(
			"id-cert-2",
			"id-cert-3",
		))
	})

	It("should enable websocket if enable on ingress class", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
						AnnotationWebSocket:   "true",
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/a", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
				Ingress(corev1.NamespaceDefault, "ingress-1", WithAnnotation(AnnotationWebSocket, "false"), WithRule("my-host.local",
					WithPath("/b", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.Listeners).To(HaveLen(1))
		Expect(create.Listeners[0].Http.Hosts).To(HaveLen(1))
		Expect(create.Listeners[0].Http.Hosts[0].Rules).To(HaveLen(2))
		Expect(create.Listeners[0].Http.Hosts[0].Rules[0].Path.Prefix).To(HaveValue(Equal("/a")))
		Expect(create.Listeners[0].Http.Hosts[0].Rules[0].WebSocket).To(HaveValue(BeTrue()))
		Expect(create.Listeners[0].Http.Hosts[0].Rules[1].Path.Prefix).To(HaveValue(Equal("/b")))
		Expect(create.Listeners[0].Http.Hosts[0].Rules[1].WebSocket).To(Or(BeNil(), HaveValue(BeFalse())))
	})

	It("should enable websocket if enable on ingress", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/a", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
				Ingress(corev1.NamespaceDefault, "ingress-1", WithAnnotation(AnnotationWebSocket, "true"), WithRule("my-host.local",
					WithPath("/b", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.Listeners).To(HaveLen(1))
		Expect(create.Listeners[0].Http.Hosts).To(HaveLen(1))
		Expect(create.Listeners[0].Http.Hosts[0].Rules).To(HaveLen(2))
		Expect(create.Listeners[0].Http.Hosts[0].Rules[0].Path.Prefix).To(HaveValue(Equal("/a")))
		Expect(create.Listeners[0].Http.Hosts[0].Rules[0].WebSocket).To(HaveValue(Or(BeNil(), HaveValue(BeFalse()))))
		Expect(create.Listeners[0].Http.Hosts[0].Rules[1].Path.Prefix).To(HaveValue(Equal("/b")))
		Expect(create.Listeners[0].Http.Hosts[0].Rules[1].WebSocket).To(HaveValue(BeTrue()))
	})

	It("should set WAF on all ports if specified on ingress class", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
						AnnotationWAFName:     "my-waf",
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
				Ingress(corev1.NamespaceDefault, "ingress-1", WithAnnotation(AnnotationHTTPPort, "8080"), WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.Listeners).To(HaveLen(2))
		Expect(create.Listeners[0].WafConfigName).To(HaveValue(Equal("my-waf")))
		Expect(create.Listeners[1].WafConfigName).To(HaveValue(Equal("my-waf")))
	})

	It("should set allowed source range on all ports if specified on ingress class", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode:         NetworkModeNodePort,
						AnnotationAllowedSourceRanges: "10.0.0.0/24,1.2.3.4/32",
					},
				},
			}, nil, nil, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.Options.AccessControl.AllowedSourceRanges).To(HaveExactElements("10.0.0.0/24", "1.2.3.4/32"))
	})

	It("should set ALB to internal if annotation is true", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
						AnnotationInternal:    "true",
					},
				},
			}, nil, nil, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.Options.PrivateNetworkOnly).To(HaveValue(BeTrue()))
		Expect(create.Options.EphemeralAddress).To(HaveValue(BeFalse()))
	})

	It("should enable access logs if annotation is true and default to false when unset", func() {
		treeEnabled, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
						AnnotationAccessLogs:  "true",
					},
				},
			}, nil, nil, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(errs).To(BeEmpty())
		createEnabled := treeEnabled.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(createEnabled.Options.AccessLogs).To(HaveValue(BeTrue()))

		treeDefault, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			}, nil, nil, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(errs).To(BeEmpty())
		createDefault := treeDefault.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(createDefault.Options.AccessLogs).To(HaveValue(BeFalse()))
	})

	It("should set ALB to static if annotation contains IP", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
						AnnotationExternalIP:  "1.2.3.4",
					},
				},
			}, nil, nil, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.ExternalAddress).To(HaveValue(Equal("1.2.3.4")))
		Expect(create.Options.EphemeralAddress).To(HaveValue(BeFalse()))
	})

	It("should return errors for paths that exceed the target pool limit ", func() {
		ingresses := []networkingv1.Ingress{}
		// We create a matrix of resources based on all sorting criteria.
		for prio := range 2 { // 2 * 2 * 2 * 3 paths = 24
			for age := range 2 { // Higher age means older
				for alphabet := range 2 {
					ingresses = append(ingresses, Ingress(corev1.NamespaceDefault,
						fmt.Sprintf("ingress-prio-%d-age-%d-%s", prio, age, string(rune('a'+alphabet))),
						func(ingress *networkingv1.Ingress) {
							ingress.CreationTimestamp = metav1.NewTime(time.Unix(100000, 0).Add(-time.Duration(age) * time.Hour))
						},
						WithAnnotation(AnnotationPriority, fmt.Sprintf("%d", prio)),
						WithRule("my-host.local",
							WithPath(fmt.Sprintf("/prio-%d-age-%d-%d-0", prio, age, alphabet), new(networkingv1.PathTypeExact),
								"my-service", networkingv1.ServiceBackendPort{Number: 80}),
							WithPath(fmt.Sprintf("/prio-%d-age-%d-%d-1", prio, age, alphabet), new(networkingv1.PathTypeExact),
								"my-service", networkingv1.ServiceBackendPort{Number: 80}),
							WithPath(fmt.Sprintf("/prio-%d-age-%d-%d-2", prio, age, alphabet), new(networkingv1.PathTypeExact),
								"my-service", networkingv1.ServiceBackendPort{Number: 80}),
						)))
				}
			}
		}
		_, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			}, ingresses, nil, []corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(ConsistOf(
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-prio-0-age-0-b"),
				"Description": Equal("Target pool limit reached. Path will be ignored."),
				"FieldPath":   Equal(field.NewPath("spec", "rules").Index(0).Child("paths").Index(0)),
			}),
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-prio-0-age-0-b"),
				"Description": Equal("Target pool limit reached. Path will be ignored."),
				"FieldPath":   Equal(field.NewPath("spec", "rules").Index(0).Child("paths").Index(1)),
			}),
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-prio-0-age-0-b"),
				"Description": Equal("Target pool limit reached. Path will be ignored."),
				"FieldPath":   Equal(field.NewPath("spec", "rules").Index(0).Child("paths").Index(2)),
			}),
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-prio-0-age-0-a"),
				"Description": Equal("Target pool limit reached. Path will be ignored."),
				"FieldPath":   Equal(field.NewPath("spec", "rules").Index(0).Child("paths").Index(2)),
			}),
		))
	})

	It("should set target pool TLS settings", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode:          NetworkModeNodePort,
						AnnotationTargetPoolTLSEnabled: "true",
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithUID("uid-1"), WithRule("my-host.local",
					WithPath("/inherit", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
					WithPath("/overwrite-disable-on-service", new(networkingv1.PathTypePrefix), "service-with-tls-disabled", networkingv1.ServiceBackendPort{Number: 80}),
				)),
				Ingress(corev1.NamespaceDefault, "ingress-2", WithUID("uid-2"), WithAnnotation(AnnotationTargetPoolTLSEnabled, "false"),
					WithRule("my-host.local",
						WithPath("/overwrite-disable-on-ingress", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
					)),
				Ingress(corev1.NamespaceDefault, "ingress-3", WithUID("uid-3"), WithAnnotation(AnnotationTargetPoolTLSCustomCa, testdata.FixtureTLS1PublicKey),
					WithRule("my-host.local",
						WithPath("/custom-ca", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
					)),
				Ingress(corev1.NamespaceDefault, "ingress-4", WithUID("uid-4"), WithAnnotation(AnnotationTargetPoolTLSSkipCertificateValidation, "true"),
					WithRule("my-host.local",
						WithPath("/skip-validation", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
					)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
				Service(corev1.NamespaceDefault, "service-with-tls-disabled", WithServiceAnnotation(AnnotationTargetPoolTLSEnabled, "false"),
					WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30001, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.TargetPools).To(HaveLen(5))
		Expect(create.TargetPools[0].TlsConfig.Enabled).To(HaveValue(BeTrue()))
		Expect(create.TargetPools[1].TlsConfig.Enabled).To(HaveValue(BeFalse()))
		Expect(create.TargetPools[2].TlsConfig.Enabled).To(HaveValue(BeFalse()))
		Expect(create.TargetPools[3].TlsConfig.CustomCa).To(HaveValue(Equal(testdata.FixtureTLS1PublicKey)))
		Expect(create.TargetPools[4].TlsConfig.SkipCertificateValidation).To(HaveValue(BeTrue()))
	})

	It("should use the log configuration from the existing load balancer", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			}, nil, nil, nil, nil, &v2api.LoadBalancer{
				Options: &v2api.LoadBalancerOptions{
					Observability: &v2api.LoadbalancerOptionObservability{
						Logs: &v2api.LoadbalancerOptionLogs{
							CredentialsRef: new("my-creds"),
							PushUrl:        new("my-push-url"),
						},
					},
				},
			}, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		update := tree.ToUpdatePayload(nil, "network-id", "region", nil)
		Expect(update.Options.Observability.Logs.CredentialsRef).To(HaveValue(Equal("my-creds")))
		Expect(update.Options.Observability.Logs.PushUrl).To(HaveValue(Equal("my-push-url")))
	})

	It("should use the version from the existing load balancer in update payload", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			}, nil, nil, nil, nil, &v2api.LoadBalancer{
				Version: new("current-version"),
			}, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		update := tree.ToUpdatePayload(nil, "network-id", "region", nil)
		Expect(update.Version).To(HaveValue(Equal("current-version")))
	})

	It("should turn implementation-specific paths into exact matchers", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/a", new(networkingv1.PathTypeImplementationSpecific), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.Listeners[0].Http.Hosts[0].Rules[0].Path.ExactMatch).To(HaveValue(Equal("/a")))
	})

	It("should return an error on duplicate paths", func() {
		_, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
				Ingress(corev1.NamespaceDefault, "ingress-2", WithAnnotation(AnnotationPriority, "10"), WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(ConsistOf(
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-1"),
				"Description": Equal("Path already exists"),
				"FieldPath":   Equal(field.NewPath("spec", "rules").Index(0).Child("paths").Index(0)),
			}),
		))
	})

	It("should drop target pools with etp=Local", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service",
					WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP),
					func(service *corev1.Service) {
						service.Spec.ExternalTrafficPolicy = corev1.ServiceExternalTrafficPolicyLocal
					},
				),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(ConsistOf(
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-1"),
				"Description": Equal("Service with externalTrafficPolicy=Local is not supported."),
				"FieldPath":   Equal(field.NewPath("spec", "rules").Index(0).Child("paths").Index(0).Child("backend", "service")),
			}),
		))
		Expect(tree.targetPools).To(BeEmpty())
	})

	It("should filter out nodes that don't meet the criteria to serve traffic", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, []corev1.Node{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "node-that-meets-all-criteria",
					},
					Status: corev1.NodeStatus{
						Addresses: []corev1.NodeAddress{
							{
								Type:    corev1.NodeInternalIP,
								Address: "10.0.0.1",
							},
						},
					},
				},
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "node-with-termination-condition",
					},
					Status: corev1.NodeStatus{
						Conditions: []corev1.NodeCondition{
							{
								Type:   ConditionNodeTermination,
								Status: corev1.ConditionTrue,
							},
						},
						Addresses: []corev1.NodeAddress{
							{
								Type:    corev1.NodeInternalIP,
								Address: "10.0.0.2",
							},
						},
					},
				},
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "node-with-tobedeleted-taint",
					},
					Spec: corev1.NodeSpec{
						Taints: []corev1.Taint{
							{
								Key: TaintToBeDeleted,
							},
						},
					},
					Status: corev1.NodeStatus{
						Addresses: []corev1.NodeAddress{
							{
								Type:    corev1.NodeInternalIP,
								Address: "10.0.0.3",
							},
						},
					},
				},
			}, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.TargetPools).To(HaveLen(1))
		Expect(create.TargetPools[0].Targets).To(ConsistOf(
			v2api.Target{
				DisplayName: new("node-that-meets-all-criteria"),
				Ip:          new("10.0.0.1"),
			},
		))
	})

	It("should filter out oldest nodes beyond 250", func() {
		// The first node doesn't qualify and should be skipped. Out of the other 251, the first one should be dropped.
		nodes := []corev1.Node{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name: "node-with-tobedeleted-taint",
				},
				Spec: corev1.NodeSpec{
					Taints: []corev1.Taint{
						{
							Key: TaintToBeDeleted,
						},
					},
				},
				Status: corev1.NodeStatus{
					Addresses: []corev1.NodeAddress{
						{
							Type:    corev1.NodeInternalIP,
							Address: "10.5.0.1",
						},
					},
				},
			},
		}

		for i := range 251 {
			// Higher i means younger node.
			nodes = append(nodes, corev1.Node{
				ObjectMeta: metav1.ObjectMeta{
					Name:              fmt.Sprintf("node-%d", i+1),
					CreationTimestamp: metav1.NewTime(time.Unix(100000, 0).Add(time.Duration(i) * time.Hour)),
				},
				Status: corev1.NodeStatus{
					Addresses: []corev1.NodeAddress{
						{
							Type:    corev1.NodeInternalIP,
							Address: fmt.Sprintf("10.0.0.%d", i+1),
						},
					},
				},
			})
		}

		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nodes, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(errs).To(BeEmpty())

		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.TargetPools).To(HaveLen(1))
		Expect(create.TargetPools[0].Targets).To(HaveLen(250))
		Expect(create.TargetPools[0].Targets).To(HaveEach(MatchFields(IgnoreExtras, Fields{
			"DisplayName": HaveValue(And(Not(Equal("node-1")), ContainSubstring("node-"))),
			"Ip":          HaveValue(And(Not(Equal("10.0.0.1")), Not(Equal("10.5.0.1")), ContainSubstring("10.0.0."))),
		})))
	})

	It("should have all slices ordered consistently", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithUID("ingress-1-uid"), WithRule("b.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "service-b", networkingv1.ServiceBackendPort{Number: 80}),
				)),
				Ingress(corev1.NamespaceDefault, "ingress-2", WithUID("ingress-2-uid"), WithAnnotation(AnnotationHTTPPort, "8080"),
					WithRule("c.local", WithPath("/", new(networkingv1.PathTypePrefix), "service-c", networkingv1.ServiceBackendPort{Number: 80})),
					WithRule("a.local", WithPath("/", new(networkingv1.PathTypePrefix), "service-a", networkingv1.ServiceBackendPort{Number: 80})),
				),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "service-c", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30002, corev1.ProtocolTCP)),
				Service(corev1.NamespaceDefault, "service-b", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30001, corev1.ProtocolTCP)),
				Service(corev1.NamespaceDefault, "service-a", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, []corev1.Node{
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "node-b",
					},
					Status: corev1.NodeStatus{
						Addresses: []corev1.NodeAddress{
							{
								Type:    corev1.NodeInternalIP,
								Address: "10.0.0.2",
							},
						},
					},
				},
				{
					ObjectMeta: metav1.ObjectMeta{
						Name: "node-a",
					},
					Status: corev1.NodeStatus{
						Addresses: []corev1.NodeAddress{
							{
								Type:    corev1.NodeInternalIP,
								Address: "10.0.0.1",
							},
						},
					},
				},
			}, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		// Sorting of path is done in a separate test.
		Expect(create.Listeners).To(HaveExactElements(
			MatchFields(IgnoreExtras, Fields{
				"Port": HaveValue(BeEquivalentTo(80)),
				"Http": HaveValue(MatchFields(IgnoreExtras, Fields{
					"Hosts": HaveExactElements(
						MatchFields(IgnoreExtras, Fields{
							"Host": HaveValue(Equal("b.local")),
						}),
					),
				})),
			}),
			MatchFields(IgnoreExtras, Fields{
				"Port": HaveValue(BeEquivalentTo(8080)),
				"Http": HaveValue(MatchFields(IgnoreExtras, Fields{
					"Hosts": HaveExactElements(
						MatchFields(IgnoreExtras, Fields{
							"Host": HaveValue(Equal("a.local")),
						}),
						MatchFields(IgnoreExtras, Fields{
							"Host": HaveValue(Equal("c.local")),
						}),
					),
				})),
			}),
		))
		haveTargets := func() types.GomegaMatcher {
			return HaveExactElements(
				MatchFields(IgnoreExtras, Fields{
					"Ip": HaveValue(Equal("10.0.0.1")),
				}),
				MatchFields(IgnoreExtras, Fields{
					"Ip": HaveValue(Equal("10.0.0.2")),
				}),
			)
		}
		Expect(create.TargetPools).To(HaveExactElements(
			MatchFields(IgnoreExtras, Fields{
				"Name":    HaveValue(Equal("ingress-1-uid-0-0")),
				"Targets": haveTargets(),
			}),
			MatchFields(IgnoreExtras, Fields{
				"Name":    HaveValue(Equal("ingress-2-uid-0-0")),
				"Targets": haveTargets(),
			}),
			MatchFields(IgnoreExtras, Fields{
				"Name":    HaveValue(Equal("ingress-2-uid-1-0")),
				"Targets": haveTargets(),
			}),
		))
	})

	It("should error if HTTPS port is out of range", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
						AnnotationHTTPSPort:   "-3",
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithTLSSecret("my-cert"), WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			[]corev1.Secret{
				{
					ObjectMeta: metav1.ObjectMeta{Namespace: corev1.NamespaceDefault, Name: "my-cert"},
					Type:       corev1.SecretTypeTLS,
					Data: map[string][]byte{
						corev1.TLSCertKey:       []byte(testdata.FixtureTLS1PublicKey),
						corev1.TLSPrivateKeyKey: []byte(testdata.FixtureTLS1PrivateKey),
					},
				},
			},
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service",
					WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP),
				),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(ConsistOf(
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-1"),
				"Description": Equal("HTTPS port is out of range."),
				"FieldPath":   BeNil(),
			}),
		))
		Expect(tree.targetPools).To(BeEmpty())
	})

	It("should error if HTTP port is out of range", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
						AnnotationHTTPPort:    "70000",
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service",
					WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP),
				),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(ConsistOf(
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-1"),
				"Description": Equal("HTTP port is out of range."),
				"FieldPath":   BeNil(),
			}),
		))
		Expect(tree.targetPools).To(BeEmpty())
	})

	It("should error if HTTPS-only ingress has no TLS secrets", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
						AnnotationHTTPSOnly:   "true",
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress(corev1.NamespaceDefault, "ingress-1", WithRule("my-host.local",
					WithPath("/", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80}),
				)),
			},
			nil,
			[]corev1.Service{
				Service(corev1.NamespaceDefault, "my-service",
					WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP),
				),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(ConsistOf(
			MatchAllFields(Fields{
				"Ingress":     testutil.HaveName("ingress-1"),
				"Description": Equal("ingress is HTTPS-only but has zero certificates. Skipping ingress."),
				"FieldPath":   Equal(field.NewPath("spec", "tls")),
			}),
		))
		Expect(tree.targetPools).To(BeEmpty())
	})

	It("should contain extraLabels", func() {
		ingressClass := &networkingv1.IngressClass{
			ObjectMeta: metav1.ObjectMeta{
				UID: k8stypes.UID(uuid.NewString()),
				Annotations: map[string]string{
					AnnotationNetworkMode: NetworkModeNodePort,
				},
			},
		}

		tree, errs, err := BuildTree(
			ingressClass, nil, nil, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", map[string]string{"foo": "bar", "bar": "foo"})
		Expect(create.Labels).To(Not(BeNil()))
		Expect(*create.Labels).To(HaveKeyWithValue("foo", "bar"))
		Expect(*create.Labels).To(HaveKeyWithValue("bar", "foo"))
		Expect(*create.Labels).To(HaveKeyWithValue(LabelIngressClassUID, string(ingressClass.UID)))
	})

	It("should not overwrite needed labels with extraLabels", func() {
		ingressClass := &networkingv1.IngressClass{
			ObjectMeta: metav1.ObjectMeta{
				UID: k8stypes.UID(uuid.NewString()),
				Annotations: map[string]string{
					AnnotationNetworkMode: NetworkModeNodePort,
				},
			},
		}

		tree, errs, err := BuildTree(
			ingressClass, nil, nil, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())

		Expect(errs).To(BeEmpty())
		create := tree.ToCreatePayload(nil, "network-id", "region", map[string]string{LabelIngressClassUID: "foobar"})
		Expect(create.Labels).To(Not(BeNil()))
		Expect(*create.Labels).To(HaveKeyWithValue(LabelIngressClassUID, string(ingressClass.UID)))
	})

	DescribeTable("parsing ingress class annotation", func(key, value, expectErr string) {
		_, _, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
						key:                   value,
					},
				},
			}, nil, nil, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		if expectErr != "" {
			Expect(err).To(MatchError(expectErr))
		} else {
			Expect(err).NotTo(HaveOccurred())
		}
	},
		Entry("external IP - valid", AnnotationExternalIP, "10.0.0.1", ""),
		Entry("external IP - UUID not supported", AnnotationExternalIP, "00000000-0000-0000-0000-000000000000",
			`failed to parse external IP annotation: ParseAddr("00000000-0000-0000-0000-000000000000"): unable to parse IP`),
		Entry("external IP - CIDR not supported", AnnotationExternalIP, "10.0.0.1/24",
			`failed to parse external IP annotation: ParseAddr("10.0.0.1/24"): unexpected character (at "/24")`),
		Entry("external IP - IPv6 not supported", AnnotationExternalIP, "2001:db8::1", "external IP annotation is not an IPv4 address"),
		Entry("plan ID - valid", AnnotationPlanID, "p10", ""),
		Entry("plan ID - invalid", AnnotationPlanID, "p1337", `invalid plan id "p1337"`),
		Entry("allowed source range - valid", AnnotationAllowedSourceRanges, "10.0.0.0/24", ""),
		Entry("allowed source range - valid list", AnnotationAllowedSourceRanges, "10.0.0.0/24,10.5.0.0/8", ""),
		Entry("allowed source range - duplicate", AnnotationAllowedSourceRanges, "10.0.0.0/24,10.5.0.0/8,10.0.0.0/24",
			"duplicate range in annotation alb.stackit.cloud/allowed-source-ranges"),
		Entry("allowed source range - invalid", AnnotationAllowedSourceRanges, "10.0.0.0/24,invalid-range",
			`IP range 1 is invalid: invalid CIDR address: invalid-range`),
		Entry("allowed source range - invalid subnet", AnnotationAllowedSourceRanges, "10.0.0.0/24,10.1.0.0/46",
			`IP range 1 is invalid: invalid CIDR address: 10.1.0.0/46`),
		Entry("internal LB - true", AnnotationInternal, "true", ""),
		Entry("internal LB - false", AnnotationInternal, "false", ""),
		Entry("internal LB - invalid", AnnotationInternal, "maybe",
			`failed to parse annotation alb.stackit.cloud/internal-alb: strconv.ParseBool: parsing "maybe": invalid syntax`),
		Entry("access logs - true", AnnotationAccessLogs, "true", ""),
		Entry("access logs - false", AnnotationAccessLogs, "false", ""),
		Entry("access logs - invalid", AnnotationAccessLogs, "maybe",
			`failed to parse annotation alb.stackit.cloud/access-logs: strconv.ParseBool: parsing "maybe": invalid syntax`),
	)

	DescribeTable("parsing ingress annotation", func(key, value, expectErr string) {
		_, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			},
			[]networkingv1.Ingress{
				Ingress("default", "ingress", WithAnnotation(key, value), WithRule("my-host.local",
					WithPath("/inherit", new(networkingv1.PathTypePrefix), "my-service", networkingv1.ServiceBackendPort{Number: 80})),
				),
			}, nil, []corev1.Service{
				Service(corev1.NamespaceDefault, "my-service", WithServiceType(corev1.ServiceTypeNodePort), WithPort("my-port", 80, 30000, corev1.ProtocolTCP)),
			}, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())
		if expectErr != "" {
			Expect(errs).To(HaveExactElements(MatchError(expectErr)))
		} else {
			Expect(errs).To(BeEmpty())
		}
	},
		Entry("TLS - enabled", AnnotationTargetPoolTLSEnabled, "t", ""),
		Entry("TLS - invalid", AnnotationTargetPoolTLSEnabled, "maybe",
			`Failed to parse annotation alb.stackit.cloud/target-pool-tls-enabled: strconv.ParseBool: parsing "maybe": invalid syntax`),
		Entry("TLS skip validation - enabled", AnnotationTargetPoolTLSSkipCertificateValidation, "true", ""),
		Entry("TLS skip validation - invalid", AnnotationTargetPoolTLSSkipCertificateValidation, "maybe",
			`Failed to parse annotation alb.stackit.cloud/target-pool-tls-skip-certificate-validation: strconv.ParseBool: parsing "maybe": invalid syntax`),
		Entry("TLS custom CA - no PEM", AnnotationTargetPoolTLSCustomCa, "no PEM",
			`Failed to parse annotation alb.stackit.cloud/target-pool-tls-custom-ca: failed to find PEM block`),
		Entry("TLS custom CA - valid", AnnotationTargetPoolTLSCustomCa, testdata.FixtureTLS1PublicKey, ""),
		Entry("websocket - false", AnnotationWebSocket, "f", ""),
		Entry("websocket - true", AnnotationWebSocket, "t", ""),
		Entry("websocket - invalid", AnnotationWebSocket, "maybe",
			`Failed to parse annotation alb.stackit.cloud/websocket: strconv.ParseBool: parsing "maybe": invalid syntax`),
		Entry("priority - positive", AnnotationPriority, "7", ""),
		Entry("priority - zero", AnnotationPriority, "0", ""),
		Entry("priority - negative", AnnotationPriority, "-2", ""),
		Entry("priority - no number", AnnotationPriority, "maybe", `Invalid priority: strconv.Atoi: parsing "maybe": invalid syntax`),
	)

	It("should create an empty ALB when there are no ingresses", func() {
		tree, errs, err := BuildTree(
			&networkingv1.IngressClass{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: map[string]string{
						AnnotationNetworkMode: NetworkModeNodePort,
					},
				},
			}, nil, nil, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).NotTo(HaveOccurred())
		Expect(errs).To(BeEmpty())

		create := tree.ToCreatePayload(nil, "network-id", "region", nil)
		Expect(create.Listeners).To(BeEmpty())
		Expect(create.TargetPools).To(BeEmpty())
	})

	It("should error when network mode is not specified", func() {
		_, _, err := BuildTree(
			&networkingv1.IngressClass{}, nil, nil, nil, nil, nil, stackitconfig.ApplicationLoadBalancerOpts{},
		)
		Expect(err).To(MatchError("annotation alb.stackit.cloud/network-mode must be set to NodePort"))
	})
})
