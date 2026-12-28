package controller

import (
	"slices"
	"strings"
	"testing"

	batchv1alpha1 "github.com/opendatahub-io/llm-d-batch-gateway-operator/api/v1alpha1"
	tlspkg "github.com/opendatahub-io/llm-d-batch-gateway-operator/internal/tls"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func minimalAsyncGateway() *batchv1alpha1.LLMBatchGateway {
	gw := minimalGateway()
	concurrency := int32(8)
	maxResponseBytes := int64(104857600)
	gw.Spec.Processor.AsyncConfig = &batchv1alpha1.AsyncProcessorSpec{
		Concurrency:          &concurrency,
		DrainTimeout:         "2m",
		GateWaitTimeout:      "90s",
		ResultHeaderPrefixes: []string{"x-vllm-omni-", "x-audio-"},
		MaxResponseBytes:     &maxResponseBytes,
		InferenceGateway: &batchv1alpha1.InferenceGatewaySpec{
			URL: testInferenceGatewayURL,
		},
		RequestMergePolicyConfig: &batchv1alpha1.AsyncRequestMergePolicySpec{
			Type: "tier-priority",
			Parameters: map[string]apiextensionsv1.JSON{
				"tier_label":      {Raw: []byte(`"tier"`)},
				"lane_objectives": {Raw: []byte(`{"reserved-interactive":"interactive"}`)},
			},
		},
		Redis: &batchv1alpha1.AsyncRedisSpec{},
	}
	return gw
}

func TestSpecToAsyncHelmValues(t *testing.T) {
	gw := minimalAsyncGateway()
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())

	ap, ok := vals["ap"].(map[string]any)
	if !ok {
		t.Fatal("vals[\"ap\"] missing or wrong type")
	}

	t.Run("image", func(t *testing.T) {
		wantRepo, wantTag := splitImage(testImages().Async)
		img := ap["image"].(map[string]any)
		if got := img["repository"]; got != wantRepo {
			t.Errorf("image.repository = %v, want %s", got, wantRepo)
		}
		if got := img["tag"]; got != wantTag {
			t.Errorf("image.tag = %v, want %s", got, wantTag)
		}
	})

	t.Run("concurrency", func(t *testing.T) {
		if got := ap["concurrency"]; got != int64(8) {
			t.Errorf("concurrency = %v, want 8", got)
		}
	})

	t.Run("igwBaseURL", func(t *testing.T) {
		if got := ap["igwBaseURL"]; got != testInferenceGatewayURL {
			t.Errorf("igwBaseURL = %v, want %s", got, testInferenceGatewayURL)
		}
	})

	t.Run("drainTimeout", func(t *testing.T) {
		if got := ap["drainTimeout"]; got != "2m" {
			t.Errorf("drainTimeout = %v, want 2m", got)
		}
	})

	t.Run("gateWaitTimeout", func(t *testing.T) {
		if got := ap["gateWaitTimeout"]; got != "90s" {
			t.Errorf("gateWaitTimeout = %v, want 90s", got)
		}
	})

	t.Run("resultHeaderPrefixes", func(t *testing.T) {
		want := []any{"x-vllm-omni-", "x-audio-"}
		if got := ap["resultHeaderPrefixes"]; !slices.Equal(got.([]any), want) {
			t.Errorf("resultHeaderPrefixes = %v, want %v", got, want)
		}
	})

	t.Run("maxResponseBytes", func(t *testing.T) {
		if got := ap["maxResponseBytes"]; got != int64(104857600) {
			t.Errorf("maxResponseBytes = %v, want 104857600", got)
		}
	})

	t.Run("requestMergePolicyConfig", func(t *testing.T) {
		got, ok := ap["requestMergePolicyConfig"].(map[string]any)
		if !ok {
			t.Fatal("requestMergePolicyConfig missing or wrong type")
		}
		if got["type"] != "tier-priority" {
			t.Errorf("requestMergePolicyConfig.type = %v, want tier-priority", got["type"])
		}
		params, ok := got["parameters"].(map[string]any)
		if !ok {
			t.Fatal("requestMergePolicyConfig.parameters missing or wrong type")
		}
		if params["tier_label"] != "tier" {
			t.Errorf("requestMergePolicyConfig.parameters.tier_label = %v, want tier", params["tier_label"])
		}
		laneObjectives, ok := params["lane_objectives"].(map[string]any)
		if !ok {
			t.Fatalf("requestMergePolicyConfig.parameters.lane_objectives = %T, want map", params["lane_objectives"])
		}
		if laneObjectives["reserved-interactive"] != "interactive" {
			t.Errorf("requestMergePolicyConfig.parameters.lane_objectives.reserved-interactive = %v, want interactive", laneObjectives["reserved-interactive"])
		}
	})

	t.Run("redis", func(t *testing.T) {
		if got := ap["transport"]; got != asyncTransportRedis {
			t.Errorf("transport = %v, want redis-sortedset", got)
		}
		transportConfig, ok := ap["transportConfig"].(map[string]any)
		if !ok {
			t.Fatal("ap.transportConfig missing or wrong type")
		}
		urlSecret, ok := transportConfig["urlSecret"].(map[string]any)
		if !ok {
			t.Fatal("ap.transportConfig.urlSecret missing or wrong type")
		}
		if got := urlSecret["name"]; got != testSecretName(gw) {
			t.Errorf("transportConfig.urlSecret.name = %v, want %s", got, testSecretName(gw))
		}
		if got := urlSecret["key"]; got != "redis-url" {
			t.Errorf("transportConfig.urlSecret.key = %v, want redis-url", got)
		}
		queues, ok := transportConfig["queues"].([]any)
		if !ok || len(queues) != 1 {
			t.Fatalf("transportConfig.queues = %v, want one queue", transportConfig["queues"])
		}
		queue := queues[0].(map[string]any)
		// With no queuesConfig the operator derives the queue the processor
		// publishes to, instead of the dispatcher default request-sortedset.
		wantQueue := asyncRequestQueueName("pool-a")
		if got := queue["queue_name"]; got != wantQueue {
			t.Errorf("transportConfig.queues[0].queue_name = %v, want %s", got, wantQueue)
		}
		if got := queue["igw_base_url"]; got != testInferenceGatewayURL {
			t.Errorf("transportConfig.queues[0].igw_base_url = %v, want %s", got, testInferenceGatewayURL)
		}
		if _, ok := ap["redis"]; ok {
			t.Error("ap.redis must not be set when using the transport surface")
		}
		if _, ok := ap["messageQueueImpl"]; ok {
			t.Error("ap.messageQueueImpl must not be set when using the transport surface")
		}
	})

	t.Run("name override", func(t *testing.T) {
		if got := vals["nameOverride"]; got != "async-processor" {
			t.Errorf("nameOverride = %v, want async-processor", got)
		}
	})
}

func TestSpecToAsyncHelmValues_NilAsyncConfig(t *testing.T) {
	gw := minimalGateway()
	gw.Spec.Processor.AsyncConfig = nil
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())

	if len(vals) != 0 {
		t.Errorf("expected empty map for nil AsyncConfig, got %v", vals)
	}
}

func TestSpecToAsyncHelmValues_TransportQueues(t *testing.T) {
	gw := minimalAsyncGateway()
	pollIntervalMs := int32(500)
	batchSize := int32(10)
	gw.Spec.Processor.AsyncConfig.Redis.PollIntervalMs = &pollIntervalMs
	gw.Spec.Processor.AsyncConfig.Redis.BatchSize = &batchSize
	gw.Spec.Processor.AsyncConfig.Redis.QueuesConfig = []batchv1alpha1.AsyncQueueConfig{
		{
			Name:           asyncRequestQueueName("pool-a"),
			WorkerPoolID:   "pool-a-workers",
			IGWBaseURL:     "http://epp-pool-a:8081",
			RequestPathURL: "/v1/completions",
			GateType:       "prometheus-budget",
			GateParams:     map[string]string{"pool": "pool-a"},
			DeadlineScaling: &batchv1alpha1.AsyncDeadlineScalingSpec{
				ThroughputRPS:    2.5,
				ColdStartSeconds: 120,
				MaxReplicas:      8,
				SafetyFactor:     0.8,
			},
		},
		{
			Name:         asyncRequestQueueName("pool-b"),
			WorkerPoolID: "pool-b-workers",
		},
	}
	gw.Spec.OTEL = &batchv1alpha1.OTELSpec{
		Endpoint:     "http://jaeger:4317",
		RedisTracing: true,
	}

	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())
	ap := vals["ap"].(map[string]any)
	transportConfig, ok := ap["transportConfig"].(map[string]any)
	if !ok {
		t.Fatal("ap.transportConfig missing or wrong type")
	}
	if got := transportConfig["poll_interval_ms"]; got != int64(500) {
		t.Errorf("transportConfig.poll_interval_ms = %v, want 500", got)
	}
	if got := transportConfig["batch_size"]; got != int64(10) {
		t.Errorf("transportConfig.batch_size = %v, want 10", got)
	}
	if got := transportConfig["enable_tracing"]; got != true {
		t.Errorf("transportConfig.enable_tracing = %v, want true", got)
	}
	queues, ok := transportConfig["queues"].([]any)
	if !ok || len(queues) != 2 {
		t.Fatalf("transportConfig.queues = %v, want two queues", transportConfig["queues"])
	}
	queue, ok := queues[0].(map[string]any)
	if !ok {
		t.Fatal("transportConfig.queues[0] is not a map")
	}
	if got := queue["queue_name"]; got != asyncRequestQueueName("pool-a") {
		t.Errorf("queue_name = %v, want %s", got, asyncRequestQueueName("pool-a"))
	}
	if got := queue["worker_pool_id"]; got != "pool-a-workers" {
		t.Errorf("worker_pool_id = %v, want pool-a-workers", got)
	}
	if got := queue["igw_base_url"]; got != "http://epp-pool-a:8081" {
		t.Errorf("igw_base_url = %v, want http://epp-pool-a:8081", got)
	}
	if got := queue["gate_type"]; got != "prometheus-budget" {
		t.Errorf("gate_type = %v, want prometheus-budget", got)
	}
	gateParams, ok := queue["gate_params"].(map[string]any)
	if !ok {
		t.Fatal("gate_params missing or wrong type")
	}
	if got := gateParams["pool"]; got != "pool-a" {
		t.Errorf("gate_params.pool = %v, want pool-a", got)
	}
	deadlineScaling, ok := queue["deadline_scaling"].(map[string]any)
	if !ok {
		t.Fatal("deadline_scaling missing or wrong type")
	}
	if got := deadlineScaling["throughput_rps"]; got != 2.5 {
		t.Errorf("deadline_scaling.throughput_rps = %v, want 2.5", got)
	}
	if got := deadlineScaling["cold_start_seconds"]; got != float64(120) {
		t.Errorf("deadline_scaling.cold_start_seconds = %v, want 120", got)
	}
	if got := deadlineScaling["max_replicas"]; got != int64(8) {
		t.Errorf("deadline_scaling.max_replicas = %v, want 8", got)
	}
	if got := deadlineScaling["safety_factor"]; got != float64(0.8) {
		t.Errorf("deadline_scaling.safety_factor = %v, want 0.8", got)
	}
	inheritedQueue, ok := queues[1].(map[string]any)
	if !ok {
		t.Fatal("transportConfig.queues[1] is not a map")
	}
	if got := inheritedQueue["igw_base_url"]; got != testInferenceGatewayURL {
		t.Errorf("transportConfig.queues[1].igw_base_url = %v, want %s", got, testInferenceGatewayURL)
	}
}

func TestSpecToAsyncHelmValues_SQLTransport(t *testing.T) {
	g := minimalAsyncGateway()
	g.Spec.Processor.ModelGateways = map[string]batchv1alpha1.ModelGatewaySpec{
		"model-a": {InferencePoolName: "pool-a"},
	}
	g.Spec.Processor.AsyncConfig.Redis = nil
	g.Spec.Processor.AsyncConfig.SQL = &batchv1alpha1.AsyncSQLSpec{
		QueuesConfig: []batchv1alpha1.AsyncQueueConfig{{Name: "request-sql"}},
	}

	vals := specToAsyncHelmValues(g, testSecretName(g), testImages())
	ap := vals["ap"].(map[string]any)
	if got := ap["transport"]; got != asyncTransportSQL {
		t.Fatalf("transport = %v, want sql", got)
	}
	transportConfig := ap["transportConfig"].(map[string]any)
	urlSecret := transportConfig["urlSecret"].(map[string]any)
	if got := urlSecret["key"]; got != "postgresql-url" {
		t.Errorf("urlSecret.key = %v, want postgresql-url", got)
	}
	if got := transportConfig["result_queue_name"]; got != asyncResultQueueName("pool-a") {
		t.Errorf("result_queue_name = %v, want %s", got, asyncResultQueueName("pool-a"))
	}
	if got := transportConfig["queues"].([]any)[0].(map[string]any)["queue_name"]; got != "request-sql" {
		t.Errorf("queue_name = %v, want request-sql", got)
	}
	if _, ok := ap["env"]; ok {
		t.Error("ap.env should not be set; the chart injects SQL_URL from transportConfig.urlSecret")
	}
}

func TestSpecToAsyncHelmValues_SQLTransportExplicitResultQueue(t *testing.T) {
	g := minimalAsyncGateway()
	g.Spec.Processor.ModelGateways = map[string]batchv1alpha1.ModelGatewaySpec{
		"model-a": {
			InferencePoolName: "pool-a",
			RequestQueueName:  "request-sql",
			ResultQueueName:   "result-sql",
		},
	}
	g.Spec.Processor.AsyncConfig.Redis = nil
	g.Spec.Processor.AsyncConfig.SQL = &batchv1alpha1.AsyncSQLSpec{}

	vals := specToAsyncHelmValues(g, testSecretName(g), testImages())
	transportConfig := vals["ap"].(map[string]any)["transportConfig"].(map[string]any)
	if got := transportConfig["result_queue_name"]; got != "result-sql" {
		t.Errorf("result_queue_name = %v, want result-sql", got)
	}
	if got := transportConfig["queues"].([]any)[0].(map[string]any)["queue_name"]; got != "request-sql" {
		t.Errorf("queue_name = %v, want request-sql", got)
	}
}

func TestSpecToAsyncHelmValues_Monitoring(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.Monitoring = &batchv1alpha1.MonitoringSpec{Enabled: true}
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())

	ap, ok := vals["ap"].(map[string]any)
	if !ok {
		t.Fatal("vals[\"ap\"] missing or wrong type")
	}
	pm, ok := ap["podMonitor"].(map[string]any)
	if !ok {
		t.Fatal("ap.podMonitor not set when monitoring is enabled")
	}
	if got := pm["enabled"]; got != true {
		t.Errorf("podMonitor.enabled = %v, want true", got)
	}
	labels, ok := pm["labels"].(map[string]any)
	if !ok {
		t.Fatal("podMonitor.labels missing")
	}
	if got := labels[odhMonitoringScrapeLabel]; got != odhMonitoringScrapeValue {
		t.Errorf("podMonitor.labels[%s] = %v, want %s", odhMonitoringScrapeLabel, got, odhMonitoringScrapeValue)
	}
}

func TestSpecToAsyncHelmValues_TLS(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.Processor.AsyncConfig.TLS = &batchv1alpha1.AsyncTLSSpec{
		SecretName:         "igw-tls",
		InsecureSkipVerify: true,
		CACertKey:          "ca.crt",
		CertKey:            "tls.crt",
		KeyKey:             "tls.key",
		MinVersion:         "VersionTLS12",
	}
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())
	ap := vals["ap"].(map[string]any)
	tls, ok := ap["tls"].(map[string]any)
	if !ok {
		t.Fatal("ap.tls not set")
	}
	if got := tls["secretName"]; got != "igw-tls" {
		t.Errorf("tls.secretName = %v, want igw-tls", got)
	}
	if got := tls["insecureSkipVerify"]; got != true {
		t.Errorf("tls.insecureSkipVerify = %v, want true", got)
	}
	if got := tls["keyKey"]; got != "tls.key" {
		t.Errorf("tls.keyKey = %v, want tls.key", got)
	}
	if got := tls["minVersion"]; got != "1.2" {
		t.Errorf("tls.minVersion = %v, want 1.2", got)
	}

	gw.Spec.Processor.AsyncConfig.TLS.MinVersion = "VersionTLS13"
	vals = specToAsyncHelmValues(gw, testSecretName(gw), testImages())
	tls = vals["ap"].(map[string]any)["tls"].(map[string]any)
	if got := tls["minVersion"]; got != "1.3" {
		t.Errorf("tls.minVersion = %v, want 1.3", got)
	}
}

func TestSpecToAsyncHelmValues_PrometheusAuth(t *testing.T) {
	const token = "/var/run/secrets/kubernetes.io/serviceaccount/token"
	const serviceCA = "/var/run/secrets/kubernetes.io/serviceaccount/service-ca.crt"
	authOf := func(spec *batchv1alpha1.AsyncPrometheusAuthSpec) (map[string]any, bool) {
		gw := minimalAsyncGateway()
		gw.Spec.Processor.AsyncConfig.PrometheusAuth = spec
		auth, ok := specToAsyncHelmValues(gw, testSecretName(gw), testImages())["ap"].(map[string]any)["prometheusAuth"].(map[string]any)
		return auth, ok
	}

	// Off by default: no block, no token.
	if auth, ok := authOf(nil); ok {
		t.Errorf("ap.prometheusAuth = %v without spec.processor.asyncConfig.prometheusAuth, want unset", auth)
	}

	// An empty block turns authentication on with the service account mount.
	auth, ok := authOf(&batchv1alpha1.AsyncPrometheusAuthSpec{})
	if !ok {
		t.Fatal("ap.prometheusAuth not set for prometheusAuth: {}")
	}
	if auth["bearerTokenFile"] != token || auth["caCertFile"] != serviceCA {
		t.Errorf("ap.prometheusAuth = %v, want the service account token and service CA", auth)
	}

	// A set path overrides only its own default.
	auth, _ = authOf(&batchv1alpha1.AsyncPrometheusAuthSpec{CACertFile: "/etc/tls/ca.crt"})
	if auth["caCertFile"] != "/etc/tls/ca.crt" || auth["bearerTokenFile"] != token {
		t.Errorf("ap.prometheusAuth = %v, want the custom CA and the default token", auth)
	}
	auth, _ = authOf(&batchv1alpha1.AsyncPrometheusAuthSpec{BearerTokenFile: "/custom/token"})
	if auth["bearerTokenFile"] != "/custom/token" || auth["caCertFile"] != serviceCA {
		t.Errorf("ap.prometheusAuth = %v, want the custom token and the default CA", auth)
	}
}

func TestSpecToAsyncHelmValues_TransformConfig(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
		RequestTransforms: []batchv1alpha1.AsyncRequestTransform{
			{Name: "gcs-whisper", Type: "gcs_uri_multipart", Parameters: map[string]string{"providers": `["whisper"]`}},
		},
	}
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())
	ap := vals["ap"].(map[string]any)
	tc, ok := ap["transformConfig"].(map[string]any)
	if !ok {
		t.Fatal("ap.transformConfig not set")
	}
	transforms, ok := tc["requestTransforms"].([]any)
	if !ok || len(transforms) != 1 {
		t.Fatalf("requestTransforms length = %d, want 1", len(transforms))
	}
	tm := transforms[0].(map[string]any)
	if got := tm["name"]; got != "gcs-whisper" {
		t.Errorf("transform.name = %v, want gcs-whisper", got)
	}
	if got := tm["type"]; got != "gcs_uri_multipart" {
		t.Errorf("transform.type = %v, want gcs_uri_multipart", got)
	}
}

func TestSpecToAsyncHelmValues_ModelServerMonitor(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.Processor.AsyncConfig.ModelServerMonitor = &batchv1alpha1.AsyncModelServerMonitorSpec{
		Enabled:  true,
		Selector: map[string]string{"llm-d.ai/role": "decode"},
		Port:     "modelserver",
		Path:     "/metrics",
		Interval: "15s",
		NamespaceSelector: &batchv1alpha1.AsyncNamespaceSelectorSpec{
			MatchNames: []string{"llm-d-optimized-baseline"},
		},
		InferencePool: "optimized-baseline",
	}
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())
	ap := vals["ap"].(map[string]any)
	msm, ok := ap["modelServerMonitor"].(map[string]any)
	if !ok {
		t.Fatal("ap.modelServerMonitor not set")
	}
	if got := msm["enabled"]; got != true {
		t.Errorf("modelServerMonitor.enabled = %v, want true", got)
	}
	if got := msm["port"]; got != "modelserver" {
		t.Errorf("modelServerMonitor.port = %v, want modelserver", got)
	}
	sel, ok := msm["selector"].(map[string]any)
	if !ok {
		t.Fatal("modelServerMonitor.selector missing")
	}
	if got := sel["llm-d.ai/role"]; got != "decode" {
		t.Errorf("selector[llm-d.ai/role] = %v, want decode", got)
	}
	nsSel, ok := msm["namespaceSelector"].(map[string]any)
	if !ok {
		t.Fatal("modelServerMonitor.namespaceSelector missing")
	}
	if got := nsSel["matchNames"].([]any); !slices.Equal(got, []any{"llm-d-optimized-baseline"}) {
		t.Errorf("modelServerMonitor.namespaceSelector.matchNames = %v, want [llm-d-optimized-baseline]", got)
	}
	if got := msm["inferencePool"]; got != "optimized-baseline" {
		t.Errorf("modelServerMonitor.inferencePool = %v, want optimized-baseline", got)
	}
}

func TestSpecToAsyncHelmValues_OTEL(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.OTEL = &batchv1alpha1.OTELSpec{
		Endpoint:     "http://jaeger:4317",
		Insecure:     true,
		Sampler:      "parentbased_traceidratio",
		SamplerArg:   "0.1",
		RedisTracing: false,
	}
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())
	ap := vals["ap"].(map[string]any)
	otel, ok := ap["otel"].(map[string]any)
	if !ok {
		t.Fatal("ap.otel not set")
	}
	if got := otel["endpoint"]; got != "http://jaeger:4317" {
		t.Errorf("otel.endpoint = %v, want http://jaeger:4317", got)
	}
	if got := otel["insecure"]; got != true {
		t.Errorf("otel.insecure = %v, want true", got)
	}
	if got := otel["redisTracing"]; got != false {
		t.Errorf("otel.redisTracing = %v, want false", got)
	}
}

func TestSpecToAsyncHelmValues_Grafana(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.Grafana = &batchv1alpha1.GrafanaSpec{Enabled: true}
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())
	ap := vals["ap"].(map[string]any)
	grafana, ok := ap["grafana"].(map[string]any)
	if !ok {
		t.Fatal("ap.grafana not set")
	}
	dashboards, ok := grafana["dashboards"].(map[string]any)
	if !ok {
		t.Fatal("ap.grafana.dashboards missing")
	}
	if got := dashboards["enabled"]; got != true {
		t.Errorf("grafana.dashboards.enabled = %v, want true", got)
	}
}

func TestSpecToAsyncHelmValues_PrometheusRule(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.PrometheusRule = &batchv1alpha1.PrometheusRuleSpec{
		Enabled: true,
		Labels:  map[string]string{"team": "ml"},
	}
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())
	ap := vals["ap"].(map[string]any)
	pr, ok := ap["prometheusRule"].(map[string]any)
	if !ok {
		t.Fatal("ap.prometheusRule not set")
	}
	if got := pr["enabled"]; got != true {
		t.Errorf("prometheusRule.enabled = %v, want true", got)
	}
	labels, ok := pr["labels"].(map[string]any)
	if !ok {
		t.Fatal("prometheusRule.labels missing")
	}
	if got := labels["team"]; got != "ml" {
		t.Errorf("prometheusRule.labels[team] = %v, want ml", got)
	}
}

func TestSpecToAsyncHelmValues_ImagePullSecrets(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.ImagePullSecrets = []corev1.LocalObjectReference{
		{Name: "registry-creds"},
		{Name: "ghcr-token"},
	}
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())
	ap := vals["ap"].(map[string]any)
	secrets, ok := ap["imagePullSecrets"].([]any)
	if !ok {
		t.Fatal("ap.imagePullSecrets not set")
	}
	if len(secrets) != 2 {
		t.Fatalf("ap.imagePullSecrets length = %d, want 2", len(secrets))
	}
	if got := secrets[0].(map[string]any)["name"]; got != "registry-creds" {
		t.Errorf("ap.imagePullSecrets[0].name = %v, want registry-creds", got)
	}
	if got := secrets[1].(map[string]any)["name"]; got != "ghcr-token" {
		t.Errorf("ap.imagePullSecrets[1].name = %v, want ghcr-token", got)
	}
}

func TestSpecToAsyncHelmValues_NoImagePullSecrets(t *testing.T) {
	gw := minimalAsyncGateway()
	vals := specToAsyncHelmValues(gw, testSecretName(gw), testImages())
	ap := vals["ap"].(map[string]any)
	if _, ok := ap["imagePullSecrets"]; ok {
		t.Error("ap.imagePullSecrets should not be set when CRD has none")
	}
}

func TestRenderAsyncChart(t *testing.T) {
	renderer, err := NewHelmRenderer("../../llm-d-async/charts/llm-d-async", testImages(), tlspkg.ProfileValues{})
	if err != nil {
		t.Fatalf("NewHelmRenderer() error: %v", err)
	}

	gw := minimalAsyncGateway()
	objects, err := renderer.RenderAsyncChart(gw, testSecretName(gw))
	if err != nil {
		t.Fatalf("RenderAsyncChart() error: %v", err)
	}

	if len(objects) == 0 {
		t.Fatal("RenderAsyncChart() returned no objects")
	}

	t.Run("component label injected", func(t *testing.T) {
		for _, obj := range objects {
			labels := obj.GetLabels()
			if got := labels[labelKeyComponent]; got != componentAsyncProcessor {
				t.Errorf("%s %s: %s = %q, want %q",
					obj.GetKind(), obj.GetName(), labelKeyComponent, got, componentAsyncProcessor)
			}
		}
	})

	t.Run("has deployment", func(t *testing.T) {
		found := false
		deploymentName := gw.Name + "-async-processor"
		for _, obj := range objects {
			if obj.GetKind() == "Deployment" {
				found = true
				if obj.GetName() != deploymentName {
					t.Errorf("Deployment name = %q, want %q", obj.GetName(), deploymentName)
				}
				selector, found, err := unstructured.NestedString(obj.Object, "spec", "selector", "matchLabels", "app.kubernetes.io/name")
				if err != nil || !found {
					t.Fatalf("Deployment selector app.kubernetes.io/name not found: %v", err)
				}
				if selector != "async-processor" {
					t.Errorf("Deployment selector app.kubernetes.io/name = %q, want async-processor", selector)
				}
				break
			}
		}
		if !found {
			t.Error("no Deployment found in rendered objects")
		}
	})
}

func TestRenderAsyncChart_SQLTransport(t *testing.T) {
	renderer, err := NewHelmRenderer("../../llm-d-async/charts/llm-d-async", testImages(), tlspkg.ProfileValues{})
	if err != nil {
		t.Fatalf("NewHelmRenderer() error: %v", err)
	}

	g := minimalAsyncGateway()
	g.Spec.Processor.AsyncConfig.Redis = nil
	g.Spec.Processor.AsyncConfig.SQL = &batchv1alpha1.AsyncSQLSpec{
		QueuesConfig: []batchv1alpha1.AsyncQueueConfig{{Name: "request-sql"}},
	}
	objects, err := renderer.RenderAsyncChart(g, testSecretName(g))
	if err != nil {
		t.Fatalf("RenderAsyncChart() SQL error: %v", err)
	}

	for _, obj := range objects {
		if obj.GetKind() != "Deployment" {
			continue
		}
		containers, found, err := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
		if err != nil || !found || len(containers) == 0 {
			t.Fatalf("SQL deployment containers not found: %v", err)
		}
		container := containers[0].(map[string]any)
		args, _, _ := unstructured.NestedStringSlice(container, "args")
		if !slices.Contains(args, "--transport=sql") {
			t.Fatalf("SQL deployment args = %v, want --transport=sql", args)
		}
		env, _, _ := unstructured.NestedSlice(container, "env")
		if !hasEnvSecret(env, "SQL_URL", testSecretName(g), "postgresql-url") {
			t.Fatalf("SQL_URL env is not wired to the PostgreSQL Secret: %v", env)
		}
		return
	}
	t.Fatal("SQL deployment not found")
}

func hasEnvSecret(env []any, name, secretName, secretKey string) bool {
	for _, raw := range env {
		entry := raw.(map[string]any)
		if entry["name"] != name {
			continue
		}
		valueFrom, ok := entry["valueFrom"].(map[string]any)
		if !ok {
			return false
		}
		secretRef, ok := valueFrom["secretKeyRef"].(map[string]any)
		return ok && secretRef["name"] == secretName && secretRef["key"] == secretKey
	}
	return false
}

func TestSpecToAsyncHelmValues_SQLDefaultQueuesDeduplicated(t *testing.T) {
	g := minimalAsyncGateway()
	g.Spec.Processor.ModelGateways = map[string]batchv1alpha1.ModelGatewaySpec{
		"model-a": {InferencePoolName: "pool-a", RequestQueueName: "request-shared", ResultQueueName: "result-a"},
		"model-b": {InferencePoolName: "pool-b", RequestQueueName: "request-shared", ResultQueueName: "result-b"},
	}
	g.Spec.Processor.AsyncConfig.Redis = nil
	g.Spec.Processor.AsyncConfig.SQL = &batchv1alpha1.AsyncSQLSpec{}
	g.Spec.Processor.AsyncConfig.ResultPollTimeout = testDuration30s

	if err := validateSpec(g); err != nil {
		t.Fatalf("validateSpec() error = %v, want nil", err)
	}
	vals := specToAsyncHelmValues(g, testSecretName(g), testImages())
	ap := vals["ap"].(map[string]any)
	queues := ap["transportConfig"].(map[string]any)["queues"].([]any)
	if len(queues) != 1 {
		t.Fatalf("len(queues) = %d, want 1 (deduplicated)", len(queues))
	}
}

func TestRenderAsyncChart_PrometheusAuthFlags(t *testing.T) {
	renderer, err := NewHelmRenderer("../../llm-d-async/charts/llm-d-async", testImages(), tlspkg.ProfileValues{})
	if err != nil {
		t.Fatalf("NewHelmRenderer() error: %v", err)
	}
	argsFor := func(auth *batchv1alpha1.AsyncPrometheusAuthSpec) []string {
		t.Helper()
		g := minimalAsyncGateway()
		g.Spec.Processor.AsyncConfig.PrometheusAuth = auth
		objects, err := renderer.RenderAsyncChart(g, testSecretName(g))
		if err != nil {
			t.Fatalf("RenderAsyncChart() error: %v", err)
		}
		for _, obj := range objects {
			if obj.GetKind() != "Deployment" {
				continue
			}
			containers, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
			args, _, _ := unstructured.NestedStringSlice(containers[0].(map[string]any), "args")
			return args
		}
		t.Fatal("async Deployment not found")
		return nil
	}

	args := argsFor(&batchv1alpha1.AsyncPrometheusAuthSpec{})
	for _, want := range []string{
		"--prometheus-bearer-token-file=/var/run/secrets/kubernetes.io/serviceaccount/token",
		"--prometheus-ca-cert=/var/run/secrets/kubernetes.io/serviceaccount/service-ca.crt",
	} {
		if !slices.Contains(args, want) {
			t.Errorf("args = %v, want %s", args, want)
		}
	}

	for _, arg := range argsFor(nil) {
		if strings.HasPrefix(arg, "--prometheus-bearer-token-file") || strings.HasPrefix(arg, "--prometheus-ca-cert") {
			t.Errorf("args contain %s without prometheusAuth, want authentication off", arg)
		}
	}
}

func TestSpecToAsyncHelmValues_S3MultipartDefaultsFromFileStore(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.FileStorage.S3.UsePathStyle = true
	gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
		RequestTransforms: []batchv1alpha1.AsyncRequestTransform{
			{Name: "media", Type: asyncTransformS3Multipart},
		},
	}
	ap := specToAsyncHelmValues(gw, testSecretName(gw), testImages())["ap"].(map[string]any)
	tm := ap["transformConfig"].(map[string]any)["requestTransforms"].([]any)[0].(map[string]any)
	params := tm["parameters"].(map[string]any)

	if got := params["endpoint"]; got != "https://s3.example.com" {
		t.Errorf("endpoint = %v, want the files store endpoint", got)
	}
	if got := params["region"]; got != "us-east-1" {
		t.Errorf("region = %v, want us-east-1", got)
	}
	if got := params["usePathStyle"]; got != true {
		t.Errorf("usePathStyle = %v, want true", got)
	}
	if got, ok := params["allowedBuckets"].([]any); !ok || !slices.Equal(got, []any{"llm-d-batch-gateway"}) {
		t.Errorf("allowedBuckets = %v, want only the files bucket", params["allowedBuckets"])
	}
}

func TestSpecToAsyncHelmValues_S3MultipartKeepsUserParams(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
		RequestTransforms: []batchv1alpha1.AsyncRequestTransform{{
			Name: "media",
			Type: asyncTransformS3Multipart,
			Parameters: map[string]string{
				"endpoint":       "http://other:8333",
				"allowedBuckets": `["shared-media"]`,
				"maxFileBytes":   "1048576",
			},
		}},
	}
	ap := specToAsyncHelmValues(gw, testSecretName(gw), testImages())["ap"].(map[string]any)
	params := ap["transformConfig"].(map[string]any)["requestTransforms"].([]any)[0].(map[string]any)["parameters"].(map[string]any)

	if got := params["endpoint"]; got != "http://other:8333" {
		t.Errorf("endpoint = %v, want the user's value", got)
	}
	if got, ok := params["allowedBuckets"].([]any); !ok || !slices.Equal(got, []any{"shared-media"}) {
		t.Errorf("allowedBuckets = %v, want the user's list", params["allowedBuckets"])
	}
	if got := params["maxFileBytes"]; got != float64(1048576) {
		t.Errorf("maxFileBytes = %v (%T), want a number", got, got)
	}
}

// A non-empty user region and an explicit false path style override the file
// store defaults; an empty region inherits the file store region.
func TestSpecToAsyncHelmValues_S3MultipartKeepsUserRegionAndPathStyle(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.FileStorage.S3.UsePathStyle = true
	gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
		RequestTransforms: []batchv1alpha1.AsyncRequestTransform{{
			Name:       "media",
			Type:       asyncTransformS3Multipart,
			Parameters: map[string]string{"region": "eu-west-1", "usePathStyle": "false"},
		}},
	}
	ap := specToAsyncHelmValues(gw, testSecretName(gw), testImages())["ap"].(map[string]any)
	params := ap["transformConfig"].(map[string]any)["requestTransforms"].([]any)[0].(map[string]any)["parameters"].(map[string]any)

	if got := params["region"]; got != "eu-west-1" {
		t.Errorf("region = %v, want the user's value", got)
	}
	if got := params["usePathStyle"]; got != false {
		t.Errorf("usePathStyle = %v (%T), want the user's false", got, got)
	}

	gw.Spec.Processor.AsyncConfig.TransformConfig.RequestTransforms[0].Parameters["region"] = ""
	ap = specToAsyncHelmValues(gw, testSecretName(gw), testImages())["ap"].(map[string]any)
	params = ap["transformConfig"].(map[string]any)["requestTransforms"].([]any)[0].(map[string]any)["parameters"].(map[string]any)
	if got := params["region"]; got != "us-east-1" {
		t.Errorf("region after empty override = %v, want the file store region us-east-1", got)
	}
}

// Validate the effective parameters before deployment, including the signing
// region that would otherwise depend on the async pod's AWS configuration.
func TestValidateS3MultipartTransforms(t *testing.T) {
	tests := []struct {
		name     string
		params   map[string]string
		gcs      bool   // use a GCS file store instead of S3
		noFiles  bool   // no file store at all
		noRegion bool   // no region configured on the S3 file store
		wantErr  string // substring; empty means accepted
	}{
		{name: "defaults from the file store"},
		{name: "missing effective region", noRegion: true, wantErr: "region must be non-empty"},
		{name: "empty region inherits file store default", params: map[string]string{"region": ""}},
		{name: "both regions empty", noRegion: true, params: map[string]string{"region": ""}, wantErr: "region must be non-empty"},
		{name: "null region overrides file store default", params: map[string]string{"region": "null"}, wantErr: "region must be non-empty"},
		{name: "explicit region without file store region", noRegion: true, params: map[string]string{"region": "eu-west-1"}},
		{name: "explicit region overrides file store default", params: map[string]string{"region": "eu-west-1"}},
		{name: "extra buckets as a JSON list", params: map[string]string{"allowedBuckets": `["llm-d-batch-gateway","media"]`}},
		{name: "maxFileBytes as a number", params: map[string]string{"maxFileBytes": "1048576"}},
		{name: "explicit usePathStyle false", params: map[string]string{"usePathStyle": "false"}},
		{name: "http endpoint", params: map[string]string{"endpoint": "http://seaweedfs:8333"}},
		{name: "allowedBuckets as a plain string", params: map[string]string{"allowedBuckets": "llm-d-batch-gateway"}, wantErr: "invalid parameters"},
		{name: "usePathStyle not a bool", params: map[string]string{"usePathStyle": "yes"}, wantErr: "invalid parameters"},
		{name: "maxFileBytes with a unit", params: map[string]string{"maxFileBytes": "25MiB"}, wantErr: "invalid parameters"},
		{name: "unknown parameter", params: map[string]string{"allowedBucket": `["llm-d-batch-gateway"]`}, wantErr: `unknown field "allowedBucket"`},
		{name: "empty allowedBuckets", params: map[string]string{"allowedBuckets": "[]"}, wantErr: "at least one entry in allowedBuckets"},
		{name: "empty bucket name", params: map[string]string{"allowedBuckets": `["llm-d-batch-gateway",""]`}, wantErr: "entries must be non-empty"},
		{name: "negative maxFileBytes", params: map[string]string{"maxFileBytes": "-1"}, wantErr: "maxFileBytes must be between"},
		{name: "endpoint without a scheme", params: map[string]string{"endpoint": "seaweedfs:8333"}, wantErr: "endpoint must be an http(s) URL"},
		{name: "endpoint with another scheme", params: map[string]string{"endpoint": "ftp://seaweedfs"}, wantErr: "endpoint must be an http(s) URL"},
		{name: "GCS file store", gcs: true, params: map[string]string{"endpoint": "http://seaweedfs:8333", "region": "us-east-1", "allowedBuckets": `["shared"]`}, wantErr: "requires spec.fileStorage.s3"},
		{name: "no file store", noFiles: true, wantErr: "requires spec.fileStorage.s3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := minimalAsyncGateway()
			if tt.noRegion {
				gw.Spec.FileStorage.S3.Region = ""
			}
			switch {
			case tt.gcs:
				gw.Spec.FileStorage = &batchv1alpha1.FileStorageSpec{GCS: &batchv1alpha1.GCSStorageSpec{Bucket: "files"}}
			case tt.noFiles:
				gw.Spec.FileStorage = nil
			}
			gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
				RequestTransforms: []batchv1alpha1.AsyncRequestTransform{
					{Name: "gcs", Type: "gcs_uri_multipart"},
					{Name: "media", Type: asyncTransformS3Multipart, Parameters: tt.params},
				},
			}
			err := validateS3MultipartTransforms(gw)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			if !strings.Contains(err.Error(), "requestTransforms[1] (media)") {
				t.Errorf("error = %v, want it to name the transform", err)
			}
		})
	}
}

func TestValidateS3MultipartTransforms_OtherTypesIgnoreRegion(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.FileStorage.S3.Region = ""
	gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
		RequestTransforms: []batchv1alpha1.AsyncRequestTransform{
			{Name: "gcs", Type: "gcs_uri_multipart"},
		},
	}
	if err := validateS3MultipartTransforms(gw); err != nil {
		t.Fatalf("non-S3 transform with empty region error = %v, want nil", err)
	}
}

// gcs_file_multipart allowedHosts must match gcsSignedURLHosts, so the
// processor never accepts a signed URL that the transform will refuse.
func TestValidateGCSFileMultipartTransforms(t *testing.T) {
	tests := []struct {
		name         string
		signedHosts  []string
		allowedHosts string // the transform's allowedHosts parameter
		noParam      bool   // leave allowedHosts out
		wantErr      string // substring; empty means accepted
	}{
		{name: "same hosts", signedHosts: []string{"storage.googleapis.com"}, allowedHosts: `["storage.googleapis.com"]`},
		{name: "same hosts in another order", signedHosts: []string{"a.example.com", "storage.googleapis.com"}, allowedHosts: `["storage.googleapis.com","a.example.com"]`},
		{name: "case and spaces ignored", signedHosts: []string{"storage.googleapis.com"}, allowedHosts: `[" Storage.GoogleAPIs.com "]`},
		{name: "extra JSON quoting", signedHosts: []string{"storage.googleapis.com"}, allowedHosts: `"[\"storage.googleapis.com\"]"`, wantErr: "allowedHosts"},
		{name: "omitted signed hosts use the gateway default", allowedHosts: `["storage.googleapis.com"]`},
		{name: "empty signed hosts use the gateway default", signedHosts: []string{}, allowedHosts: `["cdn.example.com"]`, wantErr: "must list the same hosts"},
		{name: "mismatch with default host", allowedHosts: `["cdn.example.com"]`, wantErr: "must list the same hosts"},
		{name: "extra transform host", signedHosts: []string{"storage.googleapis.com"}, allowedHosts: `["storage.googleapis.com","cdn.example.com"]`, wantErr: "must list the same hosts"},
		{name: "missing transform host", signedHosts: []string{"storage.googleapis.com", "cdn.example.com"}, allowedHosts: `["storage.googleapis.com"]`, wantErr: "must list the same hosts"},
		{name: "allowedHosts not a list", signedHosts: []string{"storage.googleapis.com"}, allowedHosts: "storage.googleapis.com", wantErr: "allowedHosts"},
		{name: "allowedHosts missing", noParam: true, wantErr: "allowedHosts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := minimalAsyncGateway()
			gw.Spec.Processor.AsyncConfig.GCSSignedURLHosts = tt.signedHosts
			params := map[string]string{"providers": `["whisper-file"]`, "maxFileBytes": "104857600"}
			if !tt.noParam {
				params["allowedHosts"] = tt.allowedHosts
			}
			gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
				RequestTransforms: []batchv1alpha1.AsyncRequestTransform{
					{Name: "gcs", Type: asyncTransformGCSURIMultipart, Parameters: map[string]string{"providers": `["whisper-uri"]`}},
					{Name: "media", Type: asyncTransformGCSFileMultipart, Parameters: params},
				},
			}
			err := validateGCSTransforms(gw)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			if !strings.Contains(err.Error(), "requestTransforms[1] (media)") {
				t.Errorf("error = %v, want it to name the transform", err)
			}
		})
	}
}

func TestValidateGCSFileMultipartTransformParameters(t *testing.T) {
	tests := []struct {
		name    string
		field   string
		value   string // Empty omits the parameter.
		wantErr string
	}{
		{name: "missing providers", field: "providers", wantErr: "providers"},
		{name: "empty provider entry", field: "providers", value: `[""]`, wantErr: "providers"},
		{name: "providers not a list", field: "providers", value: "whisper-file", wantErr: "providers"},
		{name: "missing maxFileBytes", field: "maxFileBytes", wantErr: "maxFileBytes"},
		{name: "zero maxFileBytes", field: "maxFileBytes", value: "0", wantErr: "maxFileBytes"},
		{name: "fractional maxFileBytes", field: "maxFileBytes", value: "0.5", wantErr: "maxFileBytes"},
		{name: "unknown parameter", field: "maxBytes", value: "1024", wantErr: "unknown field"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := minimalAsyncGateway()
			params := map[string]string{
				"providers":    `["whisper-file"]`,
				"allowedHosts": `["storage.googleapis.com"]`,
				"maxFileBytes": "104857600",
			}
			if tt.value == "" {
				delete(params, tt.field)
			} else {
				params[tt.field] = tt.value
			}
			gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
				RequestTransforms: []batchv1alpha1.AsyncRequestTransform{
					{Name: "media", Type: asyncTransformGCSFileMultipart, Parameters: params},
				},
			}

			err := validateGCSTransforms(gw)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// validateSpec surfaces the gcs_file_multipart host check as a validation error.
func TestValidateSpec_RejectsGCSFileMultipartHostMismatch(t *testing.T) {
	gw := newTestGateway("test-gcs-file-multipart")
	gw.Spec.Processor.AsyncConfig.GCSSignedURLHosts = []string{"storage.googleapis.com"}
	gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
		RequestTransforms: []batchv1alpha1.AsyncRequestTransform{{
			Name: "media",
			Type: asyncTransformGCSFileMultipart,
			Parameters: map[string]string{
				"providers":    `["whisper-file"]`,
				"allowedHosts": `["cdn.example.com"]`,
				"maxFileBytes": "104857600",
			},
		}},
	}
	if err := validateSpec(gw); err == nil || !strings.Contains(err.Error(), "must list the same hosts") {
		t.Fatalf("validateSpec() error = %v, want host mismatch", err)
	}
	gw.Spec.Processor.AsyncConfig.TransformConfig.RequestTransforms[0].Parameters["allowedHosts"] = `["storage.googleapis.com"]`
	if err := validateSpec(gw); err != nil {
		t.Fatalf("validateSpec() with matching hosts error = %v, want nil", err)
	}
}

// Model gateway providers must route to a GCS transform.
func TestValidateTransformProviders(t *testing.T) {
	uri := func(providers string) batchv1alpha1.AsyncRequestTransform {
		return batchv1alpha1.AsyncRequestTransform{Name: "uri", Type: asyncTransformGCSURIMultipart, Parameters: map[string]string{"providers": providers}}
	}
	file := func(providers string) batchv1alpha1.AsyncRequestTransform {
		return batchv1alpha1.AsyncRequestTransform{Name: "file", Type: asyncTransformGCSFileMultipart, Parameters: map[string]string{
			"providers":    providers,
			"allowedHosts": `["storage.googleapis.com"]`,
			"maxFileBytes": "104857600",
		}}
	}
	uriFallback := uri(`["whisper"]`)
	uriFallback.Name = "uri-fallback"
	uriUnknownParam := uri(`["whisper"]`)
	uriUnknownParam.Parameters["allowedHosts"] = `["storage.googleapis.com"]`
	tests := []struct {
		name       string
		provider   string // set on the sim-model gateway; empty means none
		transforms []batchv1alpha1.AsyncRequestTransform
		wantErr    string // substring; empty means accepted
	}{
		{name: "no provider and no transforms"},
		{name: "provider in the file transform", provider: "whisper-file", transforms: []batchv1alpha1.AsyncRequestTransform{uri(`["whisper"]`), file(`["whisper-file"]`)}},
		{name: "provider in the URI transform", provider: "whisper", transforms: []batchv1alpha1.AsyncRequestTransform{uri(`["whisper"]`)}},
		{name: "duplicate entries in one URI transform", provider: "whisper", transforms: []batchv1alpha1.AsyncRequestTransform{uri(`["whisper","whisper"]`)}},
		{name: "duplicate entries in one file transform", provider: "whisper", transforms: []batchv1alpha1.AsyncRequestTransform{file(`["whisper","whisper"]`)}},
		{name: "overlap between URI transforms keeps first match", provider: "whisper", transforms: []batchv1alpha1.AsyncRequestTransform{uri(`["whisper"]`), uriFallback}},
		{name: "other transform types are ignored", transforms: []batchv1alpha1.AsyncRequestTransform{{Name: "s3", Type: asyncTransformS3Multipart}}},
		{name: "provider without transforms", provider: "whisper-file", wantErr: `provider "whisper-file" is not listed`},
		{name: "provider not in any transform", provider: "whisper-file", transforms: []batchv1alpha1.AsyncRequestTransform{file(`["whisper"]`)}, wantErr: `provider "whisper-file" is not listed`},
		{name: "provider only in an s3_multipart transform", provider: "whisper-file", transforms: []batchv1alpha1.AsyncRequestTransform{{Name: "s3", Type: asyncTransformS3Multipart, Parameters: map[string]string{"providers": `["whisper-file"]`}}}, wantErr: "is not listed"},
		{name: "provider in two transforms", transforms: []batchv1alpha1.AsyncRequestTransform{uri(`["whisper-file"]`), file(`["whisper-file"]`)}, wantErr: `requestTransforms[1] (file): provider "whisper-file" is also listed by processor.asyncConfig.transformConfig.requestTransforms[0] (uri)`},
		{name: "provider in two transforms with file first", transforms: []batchv1alpha1.AsyncRequestTransform{file(`["whisper-file"]`), uri(`["whisper-file"]`)}, wantErr: `requestTransforms[1] (uri): provider "whisper-file" is also listed by processor.asyncConfig.transformConfig.requestTransforms[0] (file)`},
		{name: "providers as a plain string", transforms: []batchv1alpha1.AsyncRequestTransform{uri("whisper")}, wantErr: "requestTransforms[0] (uri): invalid parameters"},
		{name: "providers missing", transforms: []batchv1alpha1.AsyncRequestTransform{{Name: "uri", Type: asyncTransformGCSURIMultipart}}, wantErr: "providers must contain at least one entry"},
		{name: "empty URI providers list", transforms: []batchv1alpha1.AsyncRequestTransform{uri("[]")}, wantErr: "providers"},
		{name: "null URI providers", transforms: []batchv1alpha1.AsyncRequestTransform{uri("null")}, wantErr: "providers"},
		{name: "empty URI provider entry", transforms: []batchv1alpha1.AsyncRequestTransform{uri(`[""]`)}, wantErr: "providers"},
		{name: "whitespace URI provider entry", transforms: []batchv1alpha1.AsyncRequestTransform{uri(`[" "]`)}, wantErr: "providers"},
		{name: "padded URI provider entry", transforms: []batchv1alpha1.AsyncRequestTransform{uri(`[" whisper"]`)}, wantErr: "providers"},
		{name: "unknown URI parameter", transforms: []batchv1alpha1.AsyncRequestTransform{uriUnknownParam}, wantErr: `unknown field "allowedHosts"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gw := newTestGateway("test-transform-providers")
			gateway := gw.Spec.Processor.ModelGateways["sim-model"]
			gateway.Provider = tt.provider
			gw.Spec.Processor.ModelGateways["sim-model"] = gateway
			if tt.transforms != nil {
				gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{RequestTransforms: tt.transforms}
			}
			err := validateGCSTransforms(gw)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// validateSpec repeats the CRD rule that keeps the tenant ID from overwriting
// the provider metadata, for clusters running a CRD without that rule.
func TestValidateSpec_RejectsTenantMetadataKeyProvider(t *testing.T) {
	gw := newTestGateway("test-tenant-key-provider")
	gw.Spec.Processor.Config = &batchv1alpha1.ProcessorConfigSpec{TenantMetadataKey: "Provider"}
	if err := validateSpec(gw); err != nil {
		t.Fatalf("validateSpec() with tenantMetadataKey Provider and no model provider error = %v, want nil", err)
	}
	gateway := gw.Spec.Processor.ModelGateways["sim-model"]
	gateway.Provider = "whisper"
	gw.Spec.Processor.ModelGateways["sim-model"] = gateway
	gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
		RequestTransforms: []batchv1alpha1.AsyncRequestTransform{{Name: "uri", Type: asyncTransformGCSURIMultipart, Parameters: map[string]string{"providers": `["whisper"]`}}},
	}
	if err := validateSpec(gw); err == nil || !strings.Contains(err.Error(), "tenantMetadataKey must not be") {
		t.Fatalf("validateSpec() error = %v, want tenantMetadataKey collision", err)
	}
	gw.Spec.Processor.Config.TenantMetadataKey = "userid"
	if err := validateSpec(gw); err != nil {
		t.Fatalf("validateSpec() with tenantMetadataKey userid error = %v, want nil", err)
	}
}

// validateSpec surfaces the s3_multipart checks, so a bad transform becomes a
// ValidationFailed condition instead of a crash-looping async processor.
func TestValidateSpec_RejectsInvalidS3MultipartTransform(t *testing.T) {
	gw := newTestGateway("test-s3-multipart")
	gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
		RequestTransforms: []batchv1alpha1.AsyncRequestTransform{{
			Name:       "media",
			Type:       asyncTransformS3Multipart,
			Parameters: map[string]string{"allowedBuckets": "not-a-list"},
		}},
	}
	if err := validateSpec(gw); err == nil || !strings.Contains(err.Error(), "invalid parameters") {
		t.Fatalf("validateSpec() error = %v, want invalid parameters", err)
	}
	gw.Spec.Processor.AsyncConfig.TransformConfig.RequestTransforms[0].Parameters = map[string]string{"region": ""}
	if err := validateSpec(gw); err != nil {
		t.Fatalf("validateSpec() with empty region and file store default error = %v, want nil", err)
	}
	fileRegion := gw.Spec.FileStorage.S3.Region
	gw.Spec.FileStorage.S3.Region = ""
	if err := validateSpec(gw); err == nil || !strings.Contains(err.Error(), "region must be non-empty") {
		t.Fatalf("validateSpec() with both regions empty error = %v, want non-empty region required", err)
	}
	gw.Spec.FileStorage.S3.Region = fileRegion
	gw.Spec.Processor.AsyncConfig.TransformConfig.RequestTransforms[0].Parameters = nil
	if err := validateSpec(gw); err != nil {
		t.Fatalf("validateSpec() with defaults error = %v, want nil", err)
	}
}

func TestSpecToAsyncHelmValues_OtherTransformsGetNoS3Defaults(t *testing.T) {
	gw := minimalAsyncGateway()
	gw.Spec.FileStorage.S3.AccessKeyID = "s3admin"
	gw.Spec.Processor.AsyncConfig.TransformConfig = &batchv1alpha1.AsyncTransformConfig{
		RequestTransforms: []batchv1alpha1.AsyncRequestTransform{{Name: "gcs", Type: "gcs_uri_multipart"}},
	}
	ap := specToAsyncHelmValues(gw, testSecretName(gw), testImages())["ap"].(map[string]any)
	tm := ap["transformConfig"].(map[string]any)["requestTransforms"].([]any)[0].(map[string]any)
	if _, ok := tm["parameters"]; ok {
		t.Errorf("parameters = %v, want none", tm["parameters"])
	}
	if _, ok := ap["env"]; ok {
		t.Errorf("env = %v, want no S3 credentials", ap["env"])
	}
}

func TestRenderAsyncChart_S3MultipartCredentials(t *testing.T) {
	renderer, err := NewHelmRenderer("../../llm-d-async/charts/llm-d-async", testImages(), tlspkg.ProfileValues{})
	if err != nil {
		t.Fatalf("NewHelmRenderer() error: %v", err)
	}
	media := &batchv1alpha1.AsyncTransformConfig{
		RequestTransforms: []batchv1alpha1.AsyncRequestTransform{{Name: "media", Type: asyncTransformS3Multipart}},
	}

	containerEnv := func(t *testing.T, g *batchv1alpha1.LLMBatchGateway) []any {
		t.Helper()
		objects, err := renderer.RenderAsyncChart(g, testSecretName(g))
		if err != nil {
			t.Fatalf("RenderAsyncChart() error: %v", err)
		}
		for _, obj := range objects {
			if obj.GetKind() != "Deployment" {
				continue
			}
			containers, _, _ := unstructured.NestedSlice(obj.Object, "spec", "template", "spec", "containers")
			env, _, _ := unstructured.NestedSlice(containers[0].(map[string]any), "env")
			return env
		}
		t.Fatal("async Deployment not found")
		return nil
	}
	hasEnv := func(env []any, name string) bool {
		return slices.ContainsFunc(env, func(e any) bool { return e.(map[string]any)["name"] == name })
	}

	t.Run("static keys", func(t *testing.T) {
		g := minimalAsyncGateway()
		g.Spec.FileStorage.S3.AccessKeyID = "s3admin"
		g.Spec.Processor.AsyncConfig.TransformConfig = media
		env := containerEnv(t, g)
		if !slices.ContainsFunc(env, func(e any) bool {
			m := e.(map[string]any)
			return m["name"] == "AWS_ACCESS_KEY_ID" && m["value"] == "s3admin"
		}) {
			t.Errorf("AWS_ACCESS_KEY_ID not set from fileStorage.s3.accessKeyId: %v", env)
		}
		if !hasEnvSecret(env, "AWS_SECRET_ACCESS_KEY", testSecretName(g), "s3-secret-access-key") {
			t.Errorf("AWS_SECRET_ACCESS_KEY not wired to the gateway Secret: %v", env)
		}
		if !hasEnvSecret(env, "REDIS_URL", testSecretName(g), "redis-url") {
			t.Errorf("REDIS_URL lost when adding S3 credentials: %v", env)
		}
	})

	t.Run("default credential chain", func(t *testing.T) {
		g := minimalAsyncGateway()
		g.Spec.Processor.AsyncConfig.TransformConfig = media
		env := containerEnv(t, g)
		if hasEnv(env, "AWS_ACCESS_KEY_ID") || hasEnv(env, "AWS_SECRET_ACCESS_KEY") {
			t.Errorf("static S3 keys injected without fileStorage.s3.accessKeyId: %v", env)
		}
	})
}
