package config

import (
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/onsi/gomega/types"
	"k8s.io/apimachinery/pkg/util/validation/field"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/onsi/gomega/gstruct"
)

var _ = DescribeTable("validate",
	func(mutate func(*ALBConfig), errorMatcher types.GomegaMatcher) {
		config := ALBConfig{
			Global: GlobalOpts{
				ProjectID: uuid.NewString(),
				Region:    "eu01",
			},
			ApplicationLoadBalancer: ApplicationLoadBalancerOpts{
				NetworkID: uuid.NewString(),
			},
		}
		if mutate != nil {
			mutate(&config)
		}
		Expect(validate(&config)).To(errorMatcher)
	},

	Entry("minimal configuration",
		nil,
		HaveLen(0),
	),
	Entry("minimal configuration with labels",
		func(c *ALBConfig) {
			c.ApplicationLoadBalancer.ExtraLabels = map[string]string{
				"foo": "bar",
			}
		},
		HaveLen(0),
	),
	Entry("empty",
		func(c *ALBConfig) {
			*c = ALBConfig{}
		},
		ConsistOf(
			PointTo(MatchFields(IgnoreExtras, Fields{
				"Type":  Equal(field.ErrorTypeRequired),
				"Field": Equal("global.projectId"),
			})),
			PointTo(MatchFields(IgnoreExtras, Fields{
				"Type":  Equal(field.ErrorTypeRequired),
				"Field": Equal("global.region"),
			})),
			PointTo(MatchFields(IgnoreExtras, Fields{
				"Type":  Equal(field.ErrorTypeRequired),
				"Field": Equal("applicationLoadBalancer.networkId"),
			})),
		),
	),
	Entry("invalid label",
		func(c *ALBConfig) {
			c.ApplicationLoadBalancer.ExtraLabels = map[string]string{
				"_foobar": "bar",
			}
		},
		ConsistOf(
			PointTo(MatchFields(IgnoreExtras, Fields{
				"Type":     Equal(field.ErrorTypeInvalid),
				"Field":    Equal("applicationLoadBalancer.extraLabels"),
				"BadValue": Equal("_foobar"),
			})),
		),
	),
)

var _ = Describe("ReadALBConfigFromFile", func() {
	It("should parse healthCheck configuration and respect enable/disable toggle", func() {
		dir := GinkgoT().TempDir()

		disabledPath := filepath.Join(dir, "disabled.yaml")
		Expect(os.WriteFile(disabledPath, []byte(`
global:
  projectId: "test-project"
  region: "eu01"
applicationLoadBalancer:
  networkId: "test-network"
  healthCheck:
    useKubeProxy: false
`), 0o600)).To(Succeed())

		config, err := ReadALBConfigFromFile(disabledPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(config.ApplicationLoadBalancer.HealthCheck).NotTo(BeNil())
		Expect(config.ApplicationLoadBalancer.UseActiveHealthChecks()).To(BeFalse())

		defaultPath := filepath.Join(dir, "default.yaml")
		Expect(os.WriteFile(defaultPath, []byte(`
global:
  projectId: "test-project"
  region: "eu01"
applicationLoadBalancer:
  networkId: "test-network"
`), 0o600)).To(Succeed())

		configDefault, err := ReadALBConfigFromFile(defaultPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(configDefault.ApplicationLoadBalancer.UseActiveHealthChecks()).To(BeTrue())
	})
})
