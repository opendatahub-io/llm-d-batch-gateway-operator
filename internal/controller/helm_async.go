package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	batchv1alpha1 "github.com/opendatahub-io/llm-d-batch-gateway-operator/api/v1alpha1"
)

const (
	// The async processor's service account mount: its token, and OpenShift's
	// service CA, which signs the in-cluster monitoring endpoints.
	defaultPrometheusBearerTokenFile = "/var/run/secrets/kubernetes.io/serviceaccount/token"
	defaultPrometheusCACertFile      = "/var/run/secrets/kubernetes.io/serviceaccount/service-ca.crt"

	asyncQueuePrefix    = "llm-d-async:"
	asyncTransportRedis = "redis-sortedset"
	asyncTransportSQL   = "sql"

	// asyncTransformS3Multipart is the llm-d-async request transform that
	// turns JSON batch lines for the media endpoints into multipart bodies,
	// reading s3:// references from object storage.
	asyncTransformS3Multipart = "s3_multipart"
	// asyncTransformGCSFileMultipart is the llm-d-async request transform that
	// downloads the signed GCS URL and sends the bytes as multipart.
	asyncTransformGCSFileMultipart = "gcs_file_multipart"
	// asyncTransformGCSURIMultipart is the llm-d-async request transform that
	// sends the signed URL from gcs_uri as a multipart url field.
	asyncTransformGCSURIMultipart = "gcs_uri_multipart"
	// providerMetadataKey is the async request metadata key that the gcs_*
	// transforms read to decide which requests they handle.
	providerMetadataKey     = "provider"
	defaultGCSSignedURLHost = "storage.googleapis.com"
	s3SecretAccessKeyKey    = "s3-secret-access-key"
	// The AWS SDK default credential chain reads these, so the transform
	// picks up the static keys without any configuration of its own.
	awsAccessKeyIDEnv     = "AWS_ACCESS_KEY_ID"
	awsSecretAccessKeyEnv = "AWS_SECRET_ACCESS_KEY"
)

func asyncRequestQueueName(pool string) string {
	return asyncQueuePrefix + "requests:" + pool
}

func asyncResultQueueName(pool string) string {
	return asyncQueuePrefix + "results:" + pool
}

func (h *HelmRenderer) RenderAsyncChart(gw *batchv1alpha1.LLMBatchGateway, secretName string) ([]*unstructured.Unstructured, error) {
	return h.renderChart(gw, specToAsyncHelmValues(gw, secretName, h.images), func(obj *unstructured.Unstructured) {
		// async does not use this label to indicate component name, workaround to append it for update status
		labels := obj.GetLabels()
		if labels == nil {
			labels = make(map[string]string)
		}
		labels[labelKeyComponent] = componentAsyncProcessor
		obj.SetLabels(labels)
	})
}

// specToAsyncHelmValues maps the CRD spec to upstream llm-d-async Helm values.
func specToAsyncHelmValues(gw *batchv1alpha1.LLMBatchGateway, secretName string, images ComponentImages) map[string]any {
	ac := gw.Spec.Processor.AsyncConfig
	if ac == nil {
		return map[string]any{}
	}

	asyncRepo, asyncTag := splitImage(images.Async)
	ap := map[string]any{
		"image": map[string]any{
			"repository": asyncRepo,
			"tag":        asyncTag,
		},
	}
	if ac.Replicas != nil {
		// upstream chart currently hardcodes replicas: 1 in the template;
		// pass the value so it takes effect once upstream templates it from values.
		ap["replicaCount"] = int64(*ac.Replicas)
	}
	if ac.ImagePullPolicy != "" {
		ap["imagePullPolicy"] = string(ac.ImagePullPolicy)
	}

	if ac.Concurrency != nil {
		ap["concurrency"] = int64(*ac.Concurrency)
	}

	if ac.InferenceGateway != nil {
		ap["igwBaseURL"] = ac.InferenceGateway.URL
	}

	if ac.Resources != nil {
		ap["resources"] = resourceRequirementsToMap(ac.Resources)
	}

	setIfNotEmpty(ap, "drainTimeout", ac.DrainTimeout)
	setIfNotEmpty(ap, "gateWaitTimeout", ac.GateWaitTimeout)
	if len(ac.ResultHeaderPrefixes) > 0 {
		ap["resultHeaderPrefixes"] = toInterfaceSlice(ac.ResultHeaderPrefixes)
	}
	if ac.MaxResponseBytes != nil {
		ap["maxResponseBytes"] = *ac.MaxResponseBytes
	}
	if ac.RequestMergePolicyConfig != nil {
		policy := map[string]any{"type": ac.RequestMergePolicyConfig.Type}
		if len(ac.RequestMergePolicyConfig.Parameters) > 0 {
			policy["parameters"] = jsonValuesToInterfaceMap(ac.RequestMergePolicyConfig.Parameters)
		}
		ap["requestMergePolicyConfig"] = policy
	}

	setIfNotEmpty(ap, "prometheusURL", ac.PrometheusURL)
	setIfNotEmpty(ap, "prometheusCacheTTL", ac.PrometheusCacheTTL)
	if ac.PrometheusAuth != nil {
		ap["prometheusAuth"] = prometheusAuthValues(ac.PrometheusAuth)
	}

	gatewayURL := ""
	if ac.InferenceGateway != nil {
		gatewayURL = ac.InferenceGateway.URL
	}

	if ac.Redis != nil {
		transportConfig := map[string]any{
			"urlSecret": map[string]any{
				"name": secretName,
				"key":  "redis-url",
			},
		}
		if ac.Redis.PollIntervalMs != nil {
			transportConfig["poll_interval_ms"] = int64(*ac.Redis.PollIntervalMs)
		}
		if ac.Redis.BatchSize != nil {
			transportConfig["batch_size"] = int64(*ac.Redis.BatchSize)
		}
		if gw.Spec.OTEL != nil && gw.Spec.OTEL.RedisTracing {
			transportConfig["enable_tracing"] = true
		}

		transportConfig["queues"] = asyncQueueValues(redisQueues(gw), gatewayURL)
		ap["transport"] = asyncTransportRedis
		ap["transportConfig"] = transportConfig
	} else if ac.SQL != nil {
		transportConfig := map[string]any{
			"urlSecret": map[string]any{
				"name": secretName,
				"key":  "postgresql-url",
			},
		}
		if resultQueue := sqlResultQueueName(gw); resultQueue != "" {
			transportConfig["result_queue_name"] = resultQueue
		}
		if ac.SQL.PollIntervalMs != nil {
			transportConfig["poll_interval_ms"] = int64(*ac.SQL.PollIntervalMs)
		}
		if ac.SQL.BatchSize != nil {
			transportConfig["batch_size"] = int64(*ac.SQL.BatchSize)
		}
		if ac.SQL.ResultBatchSize != nil {
			transportConfig["result_batch_size"] = int64(*ac.SQL.ResultBatchSize)
		}
		if ac.SQL.LeaseTTLSeconds != nil {
			transportConfig["lease_ttl_seconds"] = int64(*ac.SQL.LeaseTTLSeconds)
		}
		if ac.SQL.HandoffTimeoutSeconds != nil {
			transportConfig["handoff_timeout_seconds"] = int64(*ac.SQL.HandoffTimeoutSeconds)
		}
		transportConfig["queues"] = asyncQueueValues(sqlQueues(gw), gatewayURL)
		ap["transport"] = asyncTransportSQL
		ap["transportConfig"] = transportConfig
	}

	if len(ac.WorkerPools) > 0 {
		var pools []any
		for _, wp := range ac.WorkerPools {
			pm := map[string]any{
				"id":      wp.Name,
				"workers": int64(wp.Workers),
			}
			setIfNotEmpty(pm, "gate_type", wp.GateType)
			if len(wp.GateParams) > 0 {
				pm["gate_params"] = toStringInterfaceMap(wp.GateParams)
			}
			pools = append(pools, pm)
		}
		ap["workerPools"] = pools
	}

	if ac.TLS != nil {
		tls := map[string]any{}
		setIfNotEmpty(tls, "secretName", ac.TLS.SecretName)
		tls["insecureSkipVerify"] = ac.TLS.InsecureSkipVerify
		setIfNotEmpty(tls, "caCertKey", ac.TLS.CACertKey)
		setIfNotEmpty(tls, "certKey", ac.TLS.CertKey)
		setIfNotEmpty(tls, "keyKey", ac.TLS.KeyKey)
		setIfNotEmpty(tls, "minVersion", asyncTLSMinVersion(ac.TLS.MinVersion))
		ap["tls"] = tls
	}

	// Request transforms, for example:
	//
	//	transformConfig:
	//	  requestTransforms:
	//	  - name: media
	//	    type: s3_multipart
	//	    parameters:
	//	      maxFileBytes: "26214400"
	//
	// s3_multipart parameters left unset are filled from spec.fileStorage.s3
	// (defaultS3MultipartParams), and the transform gets the file store's
	// static credentials (s3MultipartEnv).
	if ac.TransformConfig != nil && len(ac.TransformConfig.RequestTransforms) > 0 {
		var transforms []any
		s3Media := false
		for _, rt := range ac.TransformConfig.RequestTransforms {
			tm := map[string]any{
				"name": rt.Name,
				"type": rt.Type,
			}
			params := toJSONAwareMap(rt.Parameters)
			if rt.Type == asyncTransformS3Multipart {
				s3Media = true
				defaultS3MultipartParams(params, gw.Spec.FileStorage)
			}
			if len(params) > 0 {
				tm["parameters"] = params
			}
			transforms = append(transforms, tm)
		}
		ap["transformConfig"] = map[string]any{
			"requestTransforms": transforms,
		}
		if env := s3MultipartEnv(s3Media, gw.Spec.FileStorage, secretName); len(env) > 0 {
			ap["env"] = env
		}
	}

	if gw.Spec.OTEL != nil {
		otelVals := map[string]any{}
		setIfNotEmpty(otelVals, "endpoint", gw.Spec.OTEL.Endpoint)
		otelVals["insecure"] = gw.Spec.OTEL.Insecure
		setIfNotEmpty(otelVals, "sampler", gw.Spec.OTEL.Sampler)
		setIfNotEmpty(otelVals, "samplerArg", gw.Spec.OTEL.SamplerArg)
		otelVals["redisTracing"] = gw.Spec.OTEL.RedisTracing
		ap["otel"] = otelVals
	}

	if ac.ModelServerMonitor != nil && ac.ModelServerMonitor.Enabled {
		msm := map[string]any{
			"enabled": true,
		}
		if len(ac.ModelServerMonitor.Selector) > 0 {
			msm["selector"] = toStringInterfaceMap(ac.ModelServerMonitor.Selector)
		}
		setIfNotEmpty(msm, "port", ac.ModelServerMonitor.Port)
		setIfNotEmpty(msm, "path", ac.ModelServerMonitor.Path)
		setIfNotEmpty(msm, "interval", ac.ModelServerMonitor.Interval)
		if ac.ModelServerMonitor.NamespaceSelector != nil {
			ns := map[string]any{}
			if ac.ModelServerMonitor.NamespaceSelector.Any {
				ns["any"] = true
			}
			if len(ac.ModelServerMonitor.NamespaceSelector.MatchNames) > 0 {
				ns["matchNames"] = toInterfaceSlice(ac.ModelServerMonitor.NamespaceSelector.MatchNames)
			}
			if len(ns) > 0 {
				msm["namespaceSelector"] = ns
			}
		}
		setIfNotEmpty(msm, "inferencePool", ac.ModelServerMonitor.InferencePool)
		ap["modelServerMonitor"] = msm
	}

	if len(gw.Spec.ImagePullSecrets) > 0 {
		var secrets []any
		for _, s := range gw.Spec.ImagePullSecrets {
			secrets = append(secrets, map[string]any{"name": s.Name})
		}
		ap["imagePullSecrets"] = secrets
	}

	if gw.Spec.Monitoring != nil && gw.Spec.Monitoring.Enabled {
		ap["podMonitor"] = map[string]any{
			"enabled": true,
			"labels": map[string]any{
				odhMonitoringScrapeLabel: odhMonitoringScrapeValue,
			},
		}
	}

	if gw.Spec.Grafana != nil && gw.Spec.Grafana.Enabled {
		ap["grafana"] = map[string]any{
			"dashboards": map[string]any{
				"enabled": true,
			},
		}
	}

	if gw.Spec.PrometheusRule != nil && gw.Spec.PrometheusRule.Enabled {
		pr := map[string]any{
			"enabled": true,
		}
		if len(gw.Spec.PrometheusRule.Labels) > 0 {
			pr["labels"] = toStringInterfaceMap(gw.Spec.PrometheusRule.Labels)
		}
		ap["prometheusRule"] = pr
	}

	return map[string]any{
		// Preserve the resource names and Deployment selector used by the
		// previous async-processor chart during in-place operator upgrades.
		"nameOverride": "async-processor",
		"ap":           ap,
	}
}

// asyncTLSMinVersion converts the operator's shared TLS version enum into the
// value format accepted by the llm-d-async chart.
func asyncTLSMinVersion(minVersion string) string {
	switch minVersion {
	case "VersionTLS12":
		return "1.2"
	case "VersionTLS13":
		return "1.3"
	default:
		return ""
	}
}

func asyncQueueValues(queueConfigs []batchv1alpha1.AsyncQueueConfig, gatewayURL string) []any {
	queues := make([]any, 0, len(queueConfigs))
	for _, q := range queueConfigs {
		qm := map[string]any{"queue_name": q.Name}
		setIfNotEmpty(qm, "worker_pool_id", q.WorkerPoolID)
		queueGatewayURL := q.IGWBaseURL
		if queueGatewayURL == "" {
			queueGatewayURL = gatewayURL
		}
		setIfNotEmpty(qm, "igw_base_url", queueGatewayURL)
		setIfNotEmpty(qm, "request_path_url", q.RequestPathURL)
		setIfNotEmpty(qm, "gate_type", q.GateType)
		if len(q.GateParams) > 0 {
			qm["gate_params"] = toStringInterfaceMap(q.GateParams)
		}
		if q.DeadlineScaling != nil {
			ds := map[string]any{
				"throughput_rps": q.DeadlineScaling.ThroughputRPS,
				"max_replicas":   int64(q.DeadlineScaling.MaxReplicas),
			}
			if q.DeadlineScaling.ColdStartSeconds != 0 {
				ds["cold_start_seconds"] = q.DeadlineScaling.ColdStartSeconds
			}
			if q.DeadlineScaling.SafetyFactor != 0 {
				ds["safety_factor"] = q.DeadlineScaling.SafetyFactor
			}
			qm["deadline_scaling"] = ds
		}
		queues = append(queues, qm)
	}
	return queues
}

// sortedModelNames returns the model names in a stable order.
func sortedModelNames(gw *batchv1alpha1.LLMBatchGateway) []string {
	return slices.Sorted(maps.Keys(gw.Spec.Processor.ModelGateways))
}

func sortedModelGateways(gw *batchv1alpha1.LLMBatchGateway) []batchv1alpha1.ModelGatewaySpec {
	models := sortedModelNames(gw)

	gateways := make([]batchv1alpha1.ModelGatewaySpec, 0, len(models))
	for _, model := range models {
		gateways = append(gateways, gw.Spec.Processor.ModelGateways[model])
	}
	return gateways
}

// sqlResultQueueName returns the default result queue used by the SQL dispatcher.
// The dispatcher applies it only when a request does not carry its own result
// routing. The Batch Gateway processor stamps every request with
// <base>:<consumerID>, which the dispatcher honors per request, so each model
// keeps its own result queue. The first model's queue (by sorted name) is used
// only as the fallback.
func sqlResultQueueNameFor(gateway batchv1alpha1.ModelGatewaySpec) string {
	if gateway.ResultQueueName != "" {
		return gateway.ResultQueueName
	}
	return asyncResultQueueName(gateway.InferencePoolName)
}

func sqlResultQueueName(gw *batchv1alpha1.LLMBatchGateway) string {
	gateways := sortedModelGateways(gw)
	if len(gateways) == 0 {
		return ""
	}
	return sqlResultQueueNameFor(gateways[0])
}

// requestQueueNameFor returns the request queue a model publishes to.
func requestQueueNameFor(gateway batchv1alpha1.ModelGatewaySpec) string {
	if gateway.RequestQueueName != "" {
		return gateway.RequestQueueName
	}
	return asyncRequestQueueName(gateway.InferencePoolName)
}

// redisQueues returns the Redis dispatcher queues: the configured ones, or one
// per model gateway carrying the top-level Redis queue settings. The latter
// matches the request queues the batch processor publishes to.
func redisQueues(gw *batchv1alpha1.LLMBatchGateway) []batchv1alpha1.AsyncQueueConfig {
	ac := gw.Spec.Processor.AsyncConfig
	if len(ac.Redis.QueuesConfig) > 0 {
		return ac.Redis.QueuesConfig
	}
	queues := defaultAsyncQueues(gw)
	for i := range queues {
		queues[i].RequestPathURL = ac.Redis.RequestPathURL
		queues[i].GateType = ac.Redis.GateType
		queues[i].GateParams = ac.Redis.GateParams
	}
	return queues
}

// sqlQueues returns the SQL dispatcher queues: the configured ones, or one per
// model gateway.
func sqlQueues(gw *batchv1alpha1.LLMBatchGateway) []batchv1alpha1.AsyncQueueConfig {
	if ac := gw.Spec.Processor.AsyncConfig; len(ac.SQL.QueuesConfig) > 0 {
		return ac.SQL.QueuesConfig
	}
	return defaultAsyncQueues(gw)
}

// defaultAsyncQueues derives one request queue per model gateway, deduplicated by
// queue name. Used for both async transports when queuesConfig is omitted, and it
// matches the names the batch processor publishes to.
func defaultAsyncQueues(gw *batchv1alpha1.LLMBatchGateway) []batchv1alpha1.AsyncQueueConfig {
	gateways := sortedModelGateways(gw)
	queues := make([]batchv1alpha1.AsyncQueueConfig, 0, len(gateways))
	seen := make(map[string]struct{}, len(gateways))
	for _, gateway := range gateways {
		name := requestQueueNameFor(gateway)
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		queues = append(queues, batchv1alpha1.AsyncQueueConfig{Name: name})
	}
	return queues
}

// prometheusAuthValues renders prometheusAuth, filling unset paths with the
// service account mount. Only called when prometheusAuth is set: it is off by
// default, and an omitted block sends no token.
func prometheusAuthValues(auth *batchv1alpha1.AsyncPrometheusAuthSpec) map[string]any {
	values := map[string]any{
		"bearerTokenFile": defaultPrometheusBearerTokenFile,
		"caCertFile":      defaultPrometheusCACertFile,
	}
	setIfNotEmpty(values, "bearerTokenFile", auth.BearerTokenFile)
	setIfNotEmpty(values, "caCertFile", auth.CACertFile)
	return values
}

// defaultS3MultipartParams fills the s3_multipart connection parameters the
// user left unset from the gateway's S3 file store, so the transform reads the
// same store the Files API writes to. allowedBuckets defaults to the files
// bucket only: the processor confines references into that bucket to the batch
// tenant's folder, while any other bucket listed there is readable by every
// tenant.
//
// For example, with
//
//	fileStorage:
//	  s3:
//	    bucket: batch-files
//	    endpoint: http://seaweedfs.batch.svc:8333
//	    region: us-east-1
//	    usePathStyle: true
//
// and no parameters on the transform, the rendered parameters are
//
//	endpoint: http://seaweedfs.batch.svc:8333
//	region: us-east-1
//	usePathStyle: true
//	allowedBuckets: [batch-files]
//
// endpoint and region are added only when set on the file store, and
// usePathStyle only when true. Region also defaults when explicitly empty;
// other parameters the user set are never changed.
func defaultS3MultipartParams(params map[string]any, fs *batchv1alpha1.FileStorageSpec) {
	if fs == nil || fs.S3 == nil {
		return
	}
	s3 := fs.S3
	if _, ok := params["endpoint"]; !ok && s3.Endpoint != "" {
		params["endpoint"] = s3.Endpoint
	}
	if region, ok := params["region"]; (!ok || region == "") && s3.Region != "" {
		params["region"] = s3.Region
	}
	if _, ok := params["usePathStyle"]; !ok && s3.UsePathStyle {
		params["usePathStyle"] = true
	}
	if _, ok := params["allowedBuckets"]; !ok {
		params["allowedBuckets"] = []any{s3.Bucket}
	}
}

// s3MultipartEnv gives the async processor the files store's static S3
// credentials when an s3_multipart transform is configured. The transform uses
// the AWS SDK default chain; without spec.fileStorage.s3.accessKeyId the
// gateway itself uses that chain too (e.g. workload identity), so nothing is
// injected.
func s3MultipartEnv(s3Media bool, fs *batchv1alpha1.FileStorageSpec, secretName string) []any {
	if !s3Media || fs == nil || fs.S3 == nil || fs.S3.AccessKeyID == "" {
		return nil
	}
	return []any{
		map[string]any{"name": awsAccessKeyIDEnv, "value": fs.S3.AccessKeyID},
		map[string]any{
			"name": awsSecretAccessKeyEnv,
			"valueFrom": map[string]any{
				"secretKeyRef": map[string]any{
					"name": secretName,
					"key":  s3SecretAccessKeyKey,
				},
			},
		},
	}
}

// s3MultipartParams mirrors the parameters of llm-d-async's s3_multipart
// transform (pkg/asyncworker/transform/s3multipart, params). The transform
// decodes them strictly when the async processor starts, and any error stops
// the processor, taking all async dispatch down, not only media requests.
type s3MultipartParams struct {
	// Endpoint is the S3 API URL of a non-AWS store, such as SeaweedFS or
	// MinIO. Empty means AWS S3.
	Endpoint string `json:"endpoint"`
	// Region is the signing region. It must be non-empty after applying the
	// file store defaults; pod-local AWS configuration is not validated here.
	Region string `json:"region"`
	// UsePathStyle addresses objects as <endpoint>/<bucket>/<key> instead of
	// <bucket>.<endpoint>/<key>. Most S3-compatible stores require it.
	UsePathStyle bool `json:"usePathStyle"`
	// AllowedBuckets lists the only buckets s3:// references may name. It
	// must not be empty.
	AllowedBuckets []string `json:"allowedBuckets"`
	// MaxFileBytes caps the size of one media file read into a request body.
	// Zero means the transform's default, 25 MiB (vLLM's upload limit).
	MaxFileBytes int64 `json:"maxFileBytes"`
}

// validateS3MultipartTransforms rejects s3_multipart transforms the async
// processor would fail to start with, checking the parameters as rendered
// (user values plus the file store defaults) against the transform's own rules.
// It also requires spec.fileStorage.s3: the batch-gateway processor confines
// media references to the batch tenant's folder only in the S3 files bucket,
// so with any other file store every tenant could read every allowed bucket.
//
// For each s3_multipart transform it rejects:
//   - a gateway without spec.fileStorage.s3;
//   - a parameter the transform does not know, or a value of the wrong type
//     (non-string values are written as JSON in a string);
//   - an empty region after applying the file store defaults;
//   - an empty allowedBuckets, or an empty bucket name in it;
//   - a maxFileBytes below 0 or above math.MaxInt64-2;
//   - an endpoint that is not an http:// or https:// URL with a host.
func validateS3MultipartTransforms(gw *batchv1alpha1.LLMBatchGateway) error {
	ac := gw.Spec.Processor.AsyncConfig
	if ac == nil || ac.TransformConfig == nil {
		return nil
	}
	for i, rt := range ac.TransformConfig.RequestTransforms {
		if rt.Type != asyncTransformS3Multipart {
			continue
		}
		field := fmt.Sprintf("processor.asyncConfig.transformConfig.requestTransforms[%d] (%s)", i, rt.Name)
		if gw.Spec.FileStorage == nil || gw.Spec.FileStorage.S3 == nil {
			return fmt.Errorf("%s: type %q requires spec.fileStorage.s3, the only file store where media references are confined to the batch tenant's folder", field, asyncTransformS3Multipart)
		}
		params := toJSONAwareMap(rt.Parameters)
		defaultS3MultipartParams(params, gw.Spec.FileStorage)
		raw, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		var p s3MultipartParams
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return fmt.Errorf("%s: invalid parameters (non-string values are JSON in a string, e.g. allowedBuckets: '[\"my-bucket\"]'): %w", field, err)
		}
		if p.Region == "" {
			return fmt.Errorf("%s: region must be non-empty; set it in the transform parameters or spec.fileStorage.s3.region", field)
		}
		if len(p.AllowedBuckets) == 0 {
			return fmt.Errorf("%s: at least one entry in allowedBuckets is required", field)
		}
		for _, b := range p.AllowedBuckets {
			if b == "" {
				return fmt.Errorf("%s: allowedBuckets entries must be non-empty", field)
			}
		}
		if p.MaxFileBytes < 0 || p.MaxFileBytes > math.MaxInt64-2 {
			return fmt.Errorf("%s: maxFileBytes must be between 0 and %d", field, int64(math.MaxInt64-2))
		}
		if p.Endpoint != "" {
			u, err := url.Parse(p.Endpoint)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("%s: endpoint must be an http(s) URL, got %q", field, p.Endpoint)
			}
		}
	}
	return nil
}

type gcsURIMultipartParams struct {
	Providers []string `json:"providers"`
}

type gcsFileMultipartParams struct {
	gcsURIMultipartParams
	AllowedHosts []string `json:"allowedHosts"`
	MaxFileBytes int64    `json:"maxFileBytes"`
}

// validateGCSTransforms checks the parameters Helm passes to llm-d-async and
// ensures model gateway providers route to a GCS request transform.
func validateGCSTransforms(gw *batchv1alpha1.LLMBatchGateway) error {
	ac := gw.Spec.Processor.AsyncConfig
	if ac == nil {
		return nil
	}
	var transforms []batchv1alpha1.AsyncRequestTransform
	if ac.TransformConfig != nil {
		transforms = ac.TransformConfig.RequestTransforms
	}
	signedHosts := ac.GCSSignedURLHosts
	if len(signedHosts) == 0 {
		signedHosts = []string{defaultGCSSignedURLHost}
	}
	want := normalizedHostSet(signedHosts)
	type providerOwner struct {
		index int
		field string
		file  bool
	}
	owners := map[string]providerOwner{}
	for i, rt := range transforms {
		isFile := rt.Type == asyncTransformGCSFileMultipart
		if rt.Type != asyncTransformGCSURIMultipart && !isFile {
			continue
		}
		field := fmt.Sprintf("processor.asyncConfig.transformConfig.requestTransforms[%d] (%s)", i, rt.Name)
		raw, err := json.Marshal(toJSONAwareMap(rt.Parameters))
		if err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		var p gcsFileMultipartParams
		var target any = &p.gcsURIMultipartParams
		if isFile {
			target = &p
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(target); err != nil {
			return fmt.Errorf("%s: invalid parameters (use JSON arrays in strings, e.g. providers: '[\"whisper\"]'): %w", field, err)
		}
		if len(p.Providers) == 0 {
			return fmt.Errorf("%s: providers must contain at least one entry and all entries must be non-empty", field)
		}
		for _, provider := range p.Providers {
			if provider == "" || strings.TrimSpace(provider) != provider {
				return fmt.Errorf("%s: providers entries must be non-empty without leading or trailing whitespace, got %q", field, provider)
			}
		}
		if isFile {
			if p.MaxFileBytes <= 0 {
				return fmt.Errorf("%s: maxFileBytes must be a positive integer", field)
			}
			if len(p.AllowedHosts) == 0 {
				return fmt.Errorf("%s: allowedHosts must contain at least one hostname", field)
			}
			if !maps.Equal(normalizedHostSet(p.AllowedHosts), want) {
				return fmt.Errorf("%s: allowedHosts %v must list the same hosts as the effective processor.asyncConfig.gcsSignedURLHosts %v", field, p.AllowedHosts, signedHosts)
			}
		}
		for _, provider := range p.Providers {
			if first, ok := owners[provider]; ok {
				// The worker deduplicates each list and keeps first-match routing
				// between URI transforms. File transforms need their own providers.
				if first.index != i && (isFile || first.file) {
					return fmt.Errorf("%s: provider %q is also listed by %s. Use a distinct provider for gcs_file_multipart", field, provider, first.field)
				}
				continue
			}
			owners[provider] = providerOwner{index: i, field: field, file: isFile}
		}
	}
	for _, model := range slices.Sorted(maps.Keys(gw.Spec.Processor.ModelGateways)) {
		provider := gw.Spec.Processor.ModelGateways[model].Provider
		if provider == "" {
			continue
		}
		if _, ok := owners[provider]; !ok {
			return fmt.Errorf("processor.modelGateways[%s].provider %q is not listed by any %s or %s request transform; add it to a transform's providers or remove it", model, provider, asyncTransformGCSURIMultipart, asyncTransformGCSFileMultipart)
		}
	}
	return nil
}

func normalizedHostSet(hosts []string) map[string]struct{} {
	set := make(map[string]struct{}, len(hosts))
	for _, h := range hosts {
		set[strings.ToLower(strings.TrimSpace(h))] = struct{}{}
	}
	return set
}
