package main

import (
	"flag"
	"os"

	"github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress"
	ingresswebhook "github.com/stackitcloud/application-load-balancer-controller/pkg/controller/ingress/webhook"
	"github.com/stackitcloud/application-load-balancer-controller/pkg/metrics"
	albclient "github.com/stackitcloud/application-load-balancer-controller/pkg/stackit"
	stackitconfig "github.com/stackitcloud/application-load-balancer-controller/pkg/stackit/config"
	sdkconfig "github.com/stackitcloud/stackit-sdk-go/core/config"
	albsdk "github.com/stackitcloud/stackit-sdk-go/services/alb/v2api"
	certsdk "github.com/stackitcloud/stackit-sdk-go/services/certificates/v2api"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	_ "k8s.io/client-go/plugin/pkg/client/auth"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

var (
	setupLog = ctrl.Log.WithName("setup")
)

// options holds the command-line options used to initialize the controller manager.
type options struct {
	metricsAddr             string
	enableLeaderElection    bool
	leaderElectionNamespace string
	leaderElectionID        string
	probeAddr               string
	cloudConfig             string
}

func init() {
	ctrlmetrics.Registry.MustRegister(metrics.NewExporter())
}

// nolint:funlen // This function isn't awfully complex.
func main() {
	var opts options

	flag.StringVar(&opts.metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&opts.probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&opts.enableLeaderElection, "leader-elect", true,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.StringVar(&opts.leaderElectionNamespace, "leader-election-namespace", "default", "The namespace in which the leader "+
		"election resource will be created.")
	flag.StringVar(&opts.leaderElectionID, "leader-election-id", "application-load-balancer-controller.stackit.cloud", "The name of the resource that "+
		"leader election will use for holding the leader lock.")
	flag.StringVar(&opts.cloudConfig, "cloud-config", "cloud.yaml", "The path to the cloud config file.")

	zapOpts := zap.Options{}
	zapOpts.BindFlags(flag.CommandLine)
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&zapOpts)))

	config, err := stackitconfig.ReadALBConfigFromFile(opts.cloudConfig)
	if err != nil {
		setupLog.Error(err, "Failed to read cloud config")
		os.Exit(1)
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Metrics: metricsserver.Options{
			BindAddress: opts.metricsAddr,
		},
		HealthProbeBindAddress:        opts.probeAddr,
		LeaderElection:                opts.enableLeaderElection,
		LeaderElectionID:              opts.leaderElectionID,
		LeaderElectionNamespace:       opts.leaderElectionNamespace,
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}
	albOpts := []sdkconfig.ConfigurationOption{
		sdkconfig.WithUserAgent("application-load-balancer-controller"),
		sdkconfig.WithHTTPClient(metrics.NewHTTPClient("application-load-balancer-controller")),
	}
	if config.Global.APIEndpoints.ApplicationLoadBalancerAPI != "" {
		albOpts = append(albOpts, sdkconfig.WithEndpoint(config.Global.APIEndpoints.ApplicationLoadBalancerAPI))
	}

	certOpts := []sdkconfig.ConfigurationOption{
		sdkconfig.WithUserAgent("application-load-balancer-controller"),
		sdkconfig.WithHTTPClient(metrics.NewHTTPClient("application-load-balancer-controller")),
	}
	if config.Global.APIEndpoints.ApplicationLoadBalancerCertificateAPI != "" {
		certOpts = append(certOpts, sdkconfig.WithEndpoint(config.Global.APIEndpoints.ApplicationLoadBalancerCertificateAPI))
	}

	// Setup ALB API client
	sdkClient, err := albsdk.NewAPIClient(albOpts...)
	if err != nil {
		setupLog.Error(err, "unable to create ALB SDK client", "controller", "IngressClass")
		os.Exit(1)
	}
	albClient, err := albclient.NewApplicationLoadBalancerClient(sdkClient)
	if err != nil {
		setupLog.Error(err, "unable to create ALB client", "controller", "IngressClass")
		os.Exit(1)
	}

	// Setup Certificates API client
	certificateAPI, err := certsdk.NewAPIClient(certOpts...)
	if err != nil {
		setupLog.Error(err, "unable to create certificate SDK client", "controller", "IngressClass")
		os.Exit(1)
	}
	certificateClient, err := albclient.NewCertClient(certificateAPI)
	if err != nil {
		setupLog.Error(err, "unable to create Certificates client", "controller", "IngressClass")
		os.Exit(1)
	}

	ctx := ctrl.SetupSignalHandler()

	if err = (&ingress.IngressClassReconciler{
		Client:            mgr.GetClient(),
		Recorder:          mgr.GetEventRecorder("ingressclass-controller"),
		ALBClient:         albClient,
		CertificateClient: certificateClient,
		ALBConfig:         config,
	}).SetupWithManager(ctx, mgr, ""); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "IngressClass")
		os.Exit(1)
	}

	// The API reader is used instead of the cached client so that the IngressClass
	// lookups always reflect the current API server state.
	decoder := admission.NewDecoder(mgr.GetScheme())
	mgr.GetWebhookServer().Register("/validate-ingress", &webhook.Admission{
		Handler: &ingresswebhook.IngressValidator{
			Client:  mgr.GetAPIReader(),
			Decoder: decoder,
		},
	})
	mgr.GetWebhookServer().Register("/validate-ingressclass", &webhook.Admission{
		Handler: &ingresswebhook.IngressClassValidator{
			Client:  mgr.GetAPIReader(),
			Decoder: decoder,
		},
	})

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctx); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}
