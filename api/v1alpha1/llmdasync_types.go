package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

// --- Async Processor ---

// AsyncProcessorSpec configures the async-processor component that dispatches
// batch inference requests via a transport-backed queue (Redis or SQL) to
// inference gateways. It is a required part of LLMBatchGatewaySpec; the
// controller always deploys the async-processor Deployment alongside the
// core components.
// +kubebuilder:validation:XValidation:rule="!(has(self.redis) && has(self.sql))",message="asyncConfig.redis and asyncConfig.sql are mutually exclusive"
// +kubebuilder:validation:XValidation:rule="!has(self.prometheusAuth) || (has(self.prometheusURL) && self.prometheusURL.lowerAscii().startsWith('https://'))",message="prometheusURL must use https:// when prometheusAuth is set"
type AsyncProcessorSpec struct {
	// Replicas is reserved for the future desired number of async-processor pods.
	// It is currently ignored: the upstream llm-d-async chart hardcodes replicas to 1.
	// Setting this field, including 0, does not change or suspend the async processor.
	// It will take effect only after the upstream chart templates it from values.
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=0
	Replicas *int32 `json:"replicas,omitempty"`

	// Resources defines CPU and memory requests/limits for the async-processor container.
	Resources *corev1.ResourceRequirements `json:"resources,omitempty"`

	// ImagePullPolicy overrides the image pull policy for the async-processor container.
	// +kubebuilder:validation:Enum=Always;Never;IfNotPresent
	ImagePullPolicy corev1.PullPolicy `json:"imagePullPolicy,omitempty"`

	// InferenceGateway configures the connection to the inference gateway
	// EPP (EndpointPicker) service where inference requests are sent.
	InferenceGateway *InferenceGatewaySpec `json:"inferenceGateway,omitempty"`

	// Concurrency is the number of concurrent inference requests the processor dispatches.
	// +kubebuilder:default=8
	// +kubebuilder:validation:Minimum=1
	Concurrency *int32 `json:"concurrency,omitempty"`

	// DrainTimeout is the maximum time to wait for in-flight requests during shutdown (e.g. "2m").
	// +kubebuilder:default="2m"
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	DrainTimeout string `json:"drainTimeout,omitempty"`

	// GateWaitTimeout is the maximum time a worker waits at a pool gate before
	// the request is re-enqueued (e.g. "90s").
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	// +kubebuilder:validation:MaxLength=32
	GateWaitTimeout string `json:"gateWaitTimeout,omitempty"`

	// ResultPollTimeout is the maximum time the batch-gateway processor waits
	// for an async dispatch result before timing out (e.g. "30s").
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	// +kubebuilder:validation:MaxLength=32
	ResultPollTimeout string `json:"resultPollTimeout,omitempty"`

	// ResultHeaderPrefixes are the response header prefixes copied into the
	// async result metadata.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=253
	ResultHeaderPrefixes []string `json:"resultHeaderPrefixes,omitempty"`

	// MaxResponseBytes limits the size of one inference response body. Zero
	// means unlimited.
	// +optional
	// +kubebuilder:validation:Minimum=0
	MaxResponseBytes *int64 `json:"maxResponseBytes,omitempty"`

	// GCSSignedURLHosts lists the hosts the batch-gateway processor accepts in
	// signed body.file HTTPS URLs. Each entry is a lowercase hostname, with no
	// scheme, port or path.
	// If omitted or empty, the effective host list is storage.googleapis.com.
	// The allowedHosts of every gcs_file_multipart request transform must match
	// the effective host list.
	// The operator passes this list to the batch-gateway chart. It has no effect
	// until the pinned batch-gateway release supports signed URLs.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`
	GCSSignedURLHosts []string `json:"gcsSignedURLHosts,omitempty"`

	// Redis configures the Redis message queue backend.
	Redis *AsyncRedisSpec `json:"redis,omitempty"`

	// SQL configures the PostgreSQL SQL message queue backend.
	// Redis and SQL are mutually exclusive; async dispatch requires one of them.
	SQL *AsyncSQLSpec `json:"sql,omitempty"`

	// WorkerPools defines named worker pool configurations.
	// +optional
	WorkerPools []AsyncWorkerPool `json:"workerPools,omitempty"`

	// PrometheusURL is the URL of a Prometheus instance for gate metrics queries.
	// +kubebuilder:validation:MaxLength=2048
	PrometheusURL string `json:"prometheusURL,omitempty"`

	// PrometheusCacheTTL is the cache duration for Prometheus query results (e.g. "30s").
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	PrometheusCacheTTL string `json:"prometheusCacheTTL,omitempty"`

	// PrometheusAuth authenticates gate metrics queries to a Prometheus API
	// that requires it, such as OpenShift's Thanos Querier. Off when omitted.
	// Setting it, even empty ({}), turns authentication on and requires an
	// https:// prometheusURL.
	// +optional
	PrometheusAuth *AsyncPrometheusAuthSpec `json:"prometheusAuth,omitempty"`

	// TLS configures TLS for connections to inference gateways.
	TLS *AsyncTLSSpec `json:"tls,omitempty"`

	// TransformConfig modifies request bodies before forwarding to the inference gateway.
	// +optional
	TransformConfig *AsyncTransformConfig `json:"transformConfig,omitempty"`

	// RequestMergePolicyConfig selects the request merge policy and its
	// parameters.
	// +optional
	RequestMergePolicyConfig *AsyncRequestMergePolicySpec `json:"requestMergePolicyConfig,omitempty"`

	// ModelServerMonitor configs a PodMonitor that scrapes model server metrics.
	ModelServerMonitor *AsyncModelServerMonitorSpec `json:"modelServerMonitor,omitempty"`
}

// AsyncRedisSpec configures the Redis message queue backend for the async-processor.
// Presence of this field (non-nil pointer) enables Redis as the message queue backend.
type AsyncRedisSpec struct {
	// RequestPathURL is the path appended to the inference gateway URL for requests.
	// +kubebuilder:default="/v1/completions"
	// +kubebuilder:validation:MaxLength=2048
	RequestPathURL string `json:"requestPathURL,omitempty"`

	// PollIntervalMs is the polling interval in milliseconds for the Redis queue.
	// +kubebuilder:default=1000
	// +kubebuilder:validation:Minimum=100
	PollIntervalMs *int32 `json:"pollIntervalMs,omitempty"`

	// BatchSize is the number of requests to dequeue per poll cycle.
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	BatchSize *int32 `json:"batchSize,omitempty"`

	// GateType specifies the dispatch gating mechanism (e.g. "prometheus-saturation", "redis-quota").
	// +kubebuilder:validation:MaxLength=253
	GateType string `json:"gateType,omitempty"`

	// GateParams provides parameters for the gating mechanism.
	GateParams map[string]string `json:"gateParams,omitempty"`

	// QueuesConfig is a list of per-queue configurations.
	// When set, overrides the single-queue settings (RequestPathURL, GateType, etc.)
	// and must cover every request queue the processor publishes to, which is
	// derived from processor.modelGateways.
	// When omitted, one queue per processor.modelGateways entry is derived,
	// named llm-d-async:requests:<inferencePoolName> unless the model sets
	// requestQueueName; the single-queue settings above apply to each of them.
	// +optional
	QueuesConfig []AsyncQueueConfig `json:"queuesConfig,omitempty"`
}

// AsyncSQLSpec configures the PostgreSQL SQL transport for the async-processor.
// The PostgreSQL URL is read from the operator-managed Secret's
// postgresql-url key; credentials are never stored in the custom resource.
type AsyncSQLSpec struct {
	// PollIntervalMs is the interval in milliseconds for polling SQL queues.
	// +kubebuilder:default=1000
	// +kubebuilder:validation:Minimum=1
	PollIntervalMs *int32 `json:"pollIntervalMs,omitempty"`

	// BatchSize is the number of requests to dispatch per poll cycle.
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	BatchSize *int32 `json:"batchSize,omitempty"`

	// MaxConnections caps the SQL connection pool for each Batch Gateway
	// processor replica (async_dispatch.max_connections). It is separate from
	// the async processor dispatcher's own SQL pool.
	// When omitted, the chart default (8) applies. Explicit values must be positive.
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxConnections *int32 `json:"maxConnections,omitempty"`

	// ResultBatchSize is the maximum number of results written per transaction.
	// +kubebuilder:validation:Minimum=1
	ResultBatchSize *int32 `json:"resultBatchSize,omitempty"`

	// LeaseTTLSeconds controls SQL partition lease expiry after a processor stops heartbeating.
	// +kubebuilder:validation:Minimum=1
	LeaseTTLSeconds *int32 `json:"leaseTTLSeconds,omitempty"`

	// HandoffTimeoutSeconds bounds graceful partition handoff during processor shutdown.
	// +kubebuilder:validation:Minimum=1
	HandoffTimeoutSeconds *int32 `json:"handoffTimeoutSeconds,omitempty"`

	// QueuesConfig configures SQL request queues and their dispatch gates.
	// +optional
	QueuesConfig []AsyncQueueConfig `json:"queuesConfig,omitempty"`
}

// AsyncQueueConfig configures a single async-processor request queue.
type AsyncQueueConfig struct {
	// Name is the transport-specific request queue name.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// WorkerPoolID assigns this queue to a named worker pool.
	// Must match a workerPools[].name entry. Defaults to "default" if omitted.
	// +kubebuilder:validation:MaxLength=253
	WorkerPoolID string `json:"workerPoolID,omitempty"`

	// IGWBaseURL overrides the top-level asyncConfig.inferenceGateway URL for this queue.
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:Pattern=`^https?://.+$`
	IGWBaseURL string `json:"igwBaseURL,omitempty"`

	// RequestPathURL overrides the request path for this queue.
	// +kubebuilder:validation:MaxLength=2048
	RequestPathURL string `json:"requestPathURL,omitempty"`

	// GateType overrides the gating mechanism for this queue.
	// +kubebuilder:validation:MaxLength=253
	GateType string `json:"gateType,omitempty"`

	// GateParams overrides the gate parameters for this queue.
	GateParams map[string]string `json:"gateParams,omitempty"`

	// DeadlineScaling enables the experimental KEDA-oriented
	// required-replicas gauge for this queue.
	// +optional
	DeadlineScaling *AsyncDeadlineScalingSpec `json:"deadlineScaling,omitempty"`
}

// AsyncRequestMergePolicySpec configures the request merge policy.
type AsyncRequestMergePolicySpec struct {
	// Type is the merge policy type, for example "random-robin" or "tier-priority".
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=253
	Type string `json:"type"`

	// Parameters contains the policy's settings as JSON values. Nested values,
	// such as tier-priority lane_objectives, are supported.
	// +optional
	Parameters map[string]apiextensionsv1.JSON `json:"parameters,omitempty"`
}

// AsyncDeadlineScalingSpec configures the deadline-driven required-replicas gauge.
type AsyncDeadlineScalingSpec struct {
	// ThroughputRPS is the number of queue items one replica completes per second.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Minimum=0.001
	ThroughputRPS float64 `json:"throughputRps"`

	// ColdStartSeconds is how long a new replica takes to start serving.
	// +kubebuilder:default=0
	// +kubebuilder:validation:Minimum=0
	ColdStartSeconds float64 `json:"coldStartSeconds,omitempty"`

	// MaxReplicas caps the gauge value.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:Minimum=1
	MaxReplicas int32 `json:"maxReplicas"`

	// SafetyFactor shrinks usable serving time before each deadline bucket.
	// Zero means 1.
	// +kubebuilder:default=0
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1
	SafetyFactor float64 `json:"safetyFactor,omitempty"`
}

// AsyncTLSSpec configures TLS for the async processor's connections to the
// inference gateway. It applies to every queue of the dispatcher, which is a
// single process-wide client configuration.
// These rules test presence, which implies non-empty only because every key is
// MinLength=1.
// +kubebuilder:validation:XValidation:rule="!(has(self.caCertKey) || has(self.certKey) || has(self.keyKey)) || has(self.secretName)",message="tls.secretName is required when tls.caCertKey, tls.certKey or tls.keyKey are set"
// +kubebuilder:validation:XValidation:rule="has(self.certKey) == has(self.keyKey)",message="tls.certKey and tls.keyKey must both be set or both be empty"
type AsyncTLSSpec struct {
	// SecretName is the name of the Secret, in the LLMBatchGateway's namespace,
	// that holds the CA certificate and optional client certificate/key. Its
	// keys are selected with caCertKey, certKey and keyKey below.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	SecretName string `json:"secretName,omitempty"`

	// InsecureSkipVerify disables verification of the inference gateway's TLS
	// certificate. Not recommended for production; prefer caCertKey.
	InsecureSkipVerify bool `json:"insecureSkipVerify,omitempty"`

	// CACertKey is the key in SecretName holding a custom CA certificate used to
	// verify the inference gateway.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	CACertKey string `json:"caCertKey,omitempty"`

	// CertKey is the key in SecretName holding the client certificate for mutual
	// TLS. Requires keyKey.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	CertKey string `json:"certKey,omitempty"`

	// KeyKey is the key in SecretName holding the client private key for mutual
	// TLS. Requires certKey.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	KeyKey string `json:"keyKey,omitempty"`

	// MinVersion is the minimum TLS version accepted by the async processor.
	// Use VersionTLS12 only when an endpoint supports TLS 1.2 but not TLS 1.3.
	// +kubebuilder:validation:Enum=VersionTLS12;VersionTLS13
	// +kubebuilder:default=VersionTLS13
	MinVersion string `json:"minVersion,omitempty"`
}

type AsyncTransformConfig struct {
	// +optional
	RequestTransforms []AsyncRequestTransform `json:"requestTransforms,omitempty"`
}

type AsyncRequestTransform struct {
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=253
	Type string `json:"type"`

	// +optional
	Parameters map[string]string `json:"parameters,omitempty"`
}

type AsyncModelServerMonitorSpec struct {
	Enabled bool `json:"enabled,omitempty"`

	// +optional
	Selector map[string]string `json:"selector,omitempty"`

	// +kubebuilder:default="modelserver"
	// +kubebuilder:validation:MaxLength=253
	Port string `json:"port,omitempty"`

	// +kubebuilder:default="/metrics"
	// +kubebuilder:validation:MaxLength=2048
	Path string `json:"path,omitempty"`

	// +kubebuilder:default="15s"
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
	Interval string `json:"interval,omitempty"`

	// NamespaceSelector selects the namespaces to scrape for model server metrics.
	// +optional
	NamespaceSelector *AsyncNamespaceSelectorSpec `json:"namespaceSelector,omitempty"`

	// InferencePool is the fallback pool name written into the metrics when
	// a model-server pod does not carry the inference_pool label.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	InferencePool string `json:"inferencePool,omitempty"`
}

// AsyncNamespaceSelectorSpec selects namespaces for a PodMonitor.
type AsyncNamespaceSelectorSpec struct {
	// Any selects all namespaces.
	Any bool `json:"any,omitempty"`

	// MatchNames selects the listed namespaces.
	// +listType=set
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=63
	MatchNames []string `json:"matchNames,omitempty"`
}

// AsyncWorkerPool defines a named worker pool configuration for the async-processor.
type AsyncWorkerPool struct {
	// Name identifies this worker pool.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// Workers is the number of concurrent workers in this pool.
	// +kubebuilder:validation:Minimum=1
	Workers int32 `json:"workers,omitempty"`

	// GateType specifies the dispatch gating mechanism for this pool
	// (e.g. "prometheus-saturation", "prometheus-budget", "redis-quota").
	// +kubebuilder:validation:MaxLength=253
	GateType string `json:"gateType,omitempty"`

	// GateParams provides parameters for the gating mechanism.
	GateParams map[string]string `json:"gateParams,omitempty"`
}

// AsyncPrometheusAuthSpec configures how the async-processor authenticates to
// the Prometheus API at prometheusURL. Both fields are paths inside the
// async-processor container and default to its service account mount:
// /var/run/secrets/kubernetes.io/serviceaccount/token and
// /var/run/secrets/kubernetes.io/serviceaccount/service-ca.crt (OpenShift's
// service CA). The operator does not mount other files, so set a path only
// for a file the container already has.
//
// To query OpenShift's cluster monitoring, set prometheusURL to
// https://thanos-querier.openshift-monitoring.svc:9091, set prometheusAuth: {},
// and grant the async-processor service account the cluster-monitoring-view
// ClusterRole. The operator does not create that cluster-wide binding.
type AsyncPrometheusAuthSpec struct {
	// BearerTokenFile is the path to a file holding the bearer token sent with
	// every Prometheus query. It is re-read on each request, so rotated tokens apply.
	// Defaults to /var/run/secrets/kubernetes.io/serviceaccount/token.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	BearerTokenFile string `json:"bearerTokenFile,omitempty"`

	// CACertFile is the path to a PEM CA bundle used to verify the Prometheus server.
	// Defaults to /var/run/secrets/kubernetes.io/serviceaccount/service-ca.crt.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	CACertFile string `json:"caCertFile,omitempty"`
}
