package bufstream

import (
	"cmp"
	"fmt"

	"gopkg.in/yaml.v3"

	apiv2 "github.com/wandb/operator/api/v2"
	"github.com/wandb/operator/internal/controller/infra/objectstore"
)

type dataSource struct {
	EnvVar string `yaml:"env_var,omitempty"`
}

type bufstreamListener struct {
	Name             string `yaml:"name"`
	ListenAddress    string `yaml:"listen_address"`
	AdvertiseAddress string `yaml:"advertise_address,omitempty"`
}

type bufstreamKafka struct {
	Listeners []bufstreamListener `yaml:"listeners"`
}

type bufstreamS3 struct {
	URI             string      `yaml:"uri"`
	Region          string      `yaml:"region,omitempty"`
	Endpoint        string      `yaml:"endpoint,omitempty"`
	AccessKeyID     *dataSource `yaml:"access_key_id,omitempty"`
	SecretAccessKey *dataSource `yaml:"secret_access_key,omitempty"`
	ForcePathStyle  bool        `yaml:"force_path_style"`
}

type bufstreamAzure struct {
	URI             string      `yaml:"uri"`
	AccessKeyID     *dataSource `yaml:"access_key_id,omitempty"`
	SecretAccessKey *dataSource `yaml:"secret_access_key,omitempty"`
}

type bufstreamData struct {
	S3    *bufstreamS3    `yaml:"s3,omitempty"`
	GCS   string          `yaml:"gcs,omitempty"`
	Azure *bufstreamAzure `yaml:"azure,omitempty"`
}

type bufstreamEtcd struct {
	Addresses []string `yaml:"addresses"`
}

type bufstreamMetadata struct {
	Etcd bufstreamEtcd `yaml:"etcd"`
}

type bufstreamListenAddr struct {
	ListenAddress string `yaml:"listen_address"`
}

type bufstreamConfig struct {
	Version  string              `yaml:"version"`
	Cluster  string              `yaml:"cluster"`
	Kafka    bufstreamKafka      `yaml:"kafka"`
	Data     bufstreamData       `yaml:"data"`
	Metadata bufstreamMetadata   `yaml:"metadata"`
	Debug    bufstreamListenAddr `yaml:"debug"`
	Admin    bufstreamListenAddr `yaml:"admin"`
}

func storageURI(clusterName string, storage objectstore.ConnInfo) string {
	// Isolate Bufstream's objects under a dedicated key prefix (the cluster name)
	// so they never collide with W&B artifact data, which shares the same bucket.
	uri := storage.ProviderURI()
	if storage.Path != "" {
		uri = fmt.Sprintf("%s/%s", uri, storage.Path)
	}
	return fmt.Sprintf("%s/%s", uri, clusterName)
}

// Secret-backed locations can change without a W&B update. Compare the broker's
// persisted destination while allowing authentication and transport changes.
func matchesStorageLocation(config, clusterName string, storage objectstore.ConnInfo) bool {
	var current bufstreamConfig
	if err := yaml.Unmarshal([]byte(config), &current); err != nil {
		return false
	}
	data := current.Data
	uri := storageURI(clusterName, storage)
	switch storage.Provider {
	case apiv2.ObjectStoreProviderS3:
		if data.S3 == nil || data.GCS != "" || data.Azure != nil || data.S3.URI != uri {
			return false
		}
		_, existing := objectstore.SplitScheme(data.S3.Endpoint)
		_, desired := objectstore.SplitScheme(storage.EndpointURL())
		if existing == "" && desired == "" {
			// The same bucket name can exist in different AWS partitions.
			return cmp.Or(data.S3.Region, objectstore.DefaultRegion) == cmp.Or(storage.Region, objectstore.DefaultRegion)
		}
		return existing == desired
	case apiv2.ObjectStoreProviderGCS:
		return data.S3 == nil && data.Azure == nil && data.GCS == uri
	case apiv2.ObjectStoreProviderAzure:
		return data.S3 == nil && data.GCS == "" && data.Azure != nil && data.Azure.URI == uri
	default:
		return false
	}
}

// renderBufstreamConfig produces the bufstream.yaml contents for a broker that
// stores data in the configured object-store provider and metadata in the given
// etcd cluster endpoints.
func renderBufstreamConfig(clusterName, advertiseHost string, etcdAddresses []string, storage objectstore.ConnInfo) (string, error) {
	data, err := renderData(storage, storageURI(clusterName, storage))
	if err != nil {
		return "", err
	}

	cfg := bufstreamConfig{
		Version: "v1beta1",
		Cluster: clusterName,
		Kafka: bufstreamKafka{
			Listeners: []bufstreamListener{
				{
					Name:             "external",
					ListenAddress:    fmt.Sprintf("0.0.0.0:%d", KafkaListenerPort),
					AdvertiseAddress: fmt.Sprintf("%s:%d", advertiseHost, KafkaListenerPort),
				},
			},
		},
		Data: data,
		Metadata: bufstreamMetadata{
			Etcd: bufstreamEtcd{Addresses: etcdAddresses},
		},
		Debug: bufstreamListenAddr{ListenAddress: fmt.Sprintf("0.0.0.0:%d", DebugPort)},
		Admin: bufstreamListenAddr{ListenAddress: fmt.Sprintf("0.0.0.0:%d", AdminPort)},
	}

	out, err := yaml.Marshal(&cfg)
	if err != nil {
		return "", fmt.Errorf("failed to marshal bufstream config: %w", err)
	}
	return string(out), nil
}

// renderData maps the resolved object-store connection onto Bufstream's
// provider-specific data storage config.
func renderData(storage objectstore.ConnInfo, uri string) (bufstreamData, error) {
	switch storage.Provider {
	case apiv2.ObjectStoreProviderS3:
		return bufstreamData{S3: renderS3Storage(storage, uri)}, nil
	case apiv2.ObjectStoreProviderGCS:
		// GCS authenticates via workload identity / ADC, so only the bucket URI is configured.
		return bufstreamData{GCS: uri}, nil
	case apiv2.ObjectStoreProviderAzure:
		return bufstreamData{Azure: renderAzureStorage(storage, uri)}, nil
	default:
		return bufstreamData{}, fmt.Errorf("unsupported object-store provider %q", storage.Provider)
	}
}

// renderS3Storage maps the resolved connection onto Bufstream's S3 data config,
// applying the region default, endpoint, and path-style, and wiring env-var
// credential sources only when static keys are present.
func renderS3Storage(storage objectstore.ConnInfo, uri string) *bufstreamS3 {
	s3 := &bufstreamS3{
		URI:            uri,
		Region:         cmp.Or(storage.Region, objectstore.DefaultRegion),
		Endpoint:       storage.EndpointURL(),
		ForcePathStyle: storage.ForcePathStyle,
	}
	if storage.HasStaticCredentials() {
		s3.AccessKeyID = &dataSource{EnvVar: EnvStorageAccessKeyID}
		s3.SecretAccessKey = &dataSource{EnvVar: EnvStorageSecretAccessKey}
	}
	return s3
}

// renderAzureStorage maps the resolved connection onto Bufstream's Azure data
// config, wiring env-var credential sources only when static keys are present.
func renderAzureStorage(storage objectstore.ConnInfo, uri string) *bufstreamAzure {
	az := &bufstreamAzure{URI: uri}
	if storage.HasStaticCredentials() {
		az.AccessKeyID = &dataSource{EnvVar: EnvStorageAccessKeyID}
		az.SecretAccessKey = &dataSource{EnvVar: EnvStorageSecretAccessKey}
	}
	return az
}
