# Infrastructure Connection Settings

All Go URL spec components are parsed by the shared `connectors.ParseConnectionString()` into `connectors.ConnectionInfo`.
Query params are parsed per-connector via `queryparams.ParseAndValidate()` into typed structs (e.g., `RedisQueryParams`).
Weave-python env vars are defined in `services/weave-python/weave-public/weave/trace_server/environment.py`.

| Infra | Component | Setting | Type | Default | Notes |
|-------|-----------|---------|------|---------|-------|
| **Redis** | `connectors.ConnectionInfo`<br>`weave-python env` | `scheme`<br>`WEAVE_REDIS_URL.Scheme` | string | `redis` | Only `redis://` supported; TLS via query param |
| Redis | `connectors.ConnectionInfo`<br>`weave-python env` | `host`<br>`WEAVE_REDIS_URL.Host` | string | — | Required |
| Redis | `connectors.ConnectionInfo`<br>`weave-python env` | `port`<br>`WEAVE_REDIS_URL.Port` | int | — | Typically 6379; 26379 for Sentinel |
| Redis | `connectors.ConnectionInfo`<br>`weave-python env` | `username`<br>`WEAVE_REDIS_URL.Username` | string | — | Extracted but typically ignored |
| Redis | `connectors.ConnectionInfo`<br>`weave-python env` | `password`<br>`WEAVE_REDIS_URL.Password` | string | — | From userinfo |
| Redis | `connectors.RedisQueryParams` | `tls` | bool | false | Enables TLS (min TLS 1.2) |
| Redis | `connectors.RedisQueryParams` | `caCertPath` | string | — | Path to CA certificate file |
| Redis | `connectors.RedisQueryParams` | `ttlInSeconds` | int64 | 0 | Cache TTL |
| Redis | `connectors.RedisQueryParams` | `master` | string | — | Sentinel master name; enables failover mode |
| Redis | `connectors.RedisQueryParams` | `cluster` | bool | false | Enables Redis Cluster mode |
| Redis | `connectors.RedisQueryParams` | `poolSize` | int | 0 (auto) | Connection pool size |
| Redis | `connectors.RedisQueryParams` | `poolSizeMultiple` | int | — | Multiple of GOMAXPROCS |
| Redis | `connectors.RedisQueryParams` | `minIdleConns` | int | 0 | Minimum idle connections |
| Redis | `connectors.RedisQueryParams` | `dialTimeout` | duration | — | Dial timeout |
| Redis | `connectors.RedisQueryParams` | `readTimeout` | duration | — | Read timeout |
| Redis | `connectors.RedisQueryParams` | `writeTimeout` | duration | — | Write timeout |
| Redis | `connectors.RedisQueryParams` | `contextTimeoutEnabled` | bool | — | Enable context-based timeouts |
| Redis | `connectors.RedisQueryParams` | `poolTimeout` | duration | — | Pool wait timeout |
| Redis | `connectors.RedisQueryParams` | `connMaxIdleTime` | duration | — | Max idle connection lifetime |
| Redis | `connectors.RedisQueryParams` | `connMaxLifetime` | duration | — | Max connection lifetime |
| Redis | `connectors.RedisQueryParams` | `connMaxLifetimeJitter` | duration | — | Jitter for connection lifetime |
| Redis | `connectors.RedisQueryParams` | `maxRetries` | int | — | Max retry attempts |
| Redis | `connectors.RedisQueryParams` | `dialerRetries` | int | — | Dialer-specific retries |
| Redis | `connectors.RedisQueryParams` | `maxConcurrentDials` | int | — | Concurrent dial limit |
| Redis | `connectors.RedisQueryParams` | `dialerRetryTimeout` | duration | — | Timeout for dialer retries |
| Redis | `connectors.RedisQueryParams` | `minRetryBackoff` | duration | — | Min exponential backoff |
| Redis | `connectors.RedisQueryParams` | `maxRetryBackoff` | duration | — | Max exponential backoff |
| Redis | `connectors.RedisQueryParams` | `minDialerRetryBackoff` | duration | — | Min dialer backoff |
| Redis | `connectors.RedisQueryParams` | `maxDialerRetryBackoff` | duration | — | Max dialer backoff |
| **MySQL** | `connectors.ConnectionInfo` | `scheme` | string | `mysql` | Also: `mysql-replica`, `cloudsql`, `cloudsql-replica` |
| MySQL | `connectors.ConnectionInfo` | `host` | string | — | Required |
| MySQL | `connectors.ConnectionInfo` | `port` | int | 3306 | — |
| MySQL | `connectors.ConnectionInfo` | `username` | string | — | DB user |
| MySQL | `connectors.ConnectionInfo` | `password` | string | — | DB password |
| MySQL | `connectors.ConnectionInfo` | `path (database)` | string | — | Database name |
| MySQL | `connectors.MySQLQueryParams` | `tls` | string | — | `true`, `false`, `skip-verify`, `preferred`, `custom` |
| MySQL | `connectors.MySQLQueryParams` | `ssl-ca` | string | — | CA cert path (required for tls=custom) |
| MySQL | `connectors.MySQLQueryParams` | `ssl-cert` | string | — | Client cert path (optional for tls=custom) |
| MySQL | `connectors.MySQLQueryParams` | `ssl-key` | string | — | Client key path (optional for tls=custom) |
| **ClickHouse** | `connectors.ConnectionInfo` | `scheme` | string | `clickhouse` | Also: `clickhouse-sql` |
| ClickHouse | `connectors.ConnectionInfo`<br>`weave-python env` | `host`<br>`WF_CLICKHOUSE_HOST` | string | `localhost` | Required |
| ClickHouse | `connectors.ConnectionInfo`<br>`weave-python env` | `port`<br>`WF_CLICKHOUSE_PORT` | int | 9000 / 8123 | Go: 9000 native, 8123 HTTP; Python default: 8123 |
| ClickHouse | `connectors.ConnectionInfo`<br>`weave-python env` | `username`<br>`WF_CLICKHOUSE_USER` | string | `default` | DB user |
| ClickHouse | `connectors.ConnectionInfo`<br>`weave-python env` | `password`<br>`WF_CLICKHOUSE_PASS` | string | `""` | DB password |
| ClickHouse | `connectors.ConnectionInfo`<br>`weave-python env` | `path (database)`<br>`WF_CLICKHOUSE_DATABASE` | string | `default` | Database name |
| ClickHouse | `connectors.ClickhouseQueryParams` | `tls` | bool | true | Enables TLS (min TLS 1.3); Python auto-detects via port 8443 |
| ClickHouse | `connectors.ClickhouseQueryParams` | `max_idle_conns` | int | 5 | Max idle connections |
| ClickHouse | `connectors.ClickhouseQueryParams` | `max_open_conns` | int | idle+5 | Max open connections |
| ClickHouse | `connectors.ClickhouseQueryParams` | `conn_max_lifetime` | duration | 10m | Max connection lifetime |
| ClickHouse | `connectors.ClickhouseQueryParams` | `dial_timeout` | duration | 30s | Connection timeout |
| ClickHouse | `connectors.ClickhouseQueryParams` | `client_name` | string | `megabinary` | Client identifier |
| ClickHouse | `connectors.ClickhouseQueryParams` | `protocol` | string | `native` | `native` or `http` |
| ClickHouse | `connectors.ClickhouseQueryParams` | `fail-fast` | bool | false | Fail fast on connection errors |
| ClickHouse | `connectors.ClickhouseQueryParams` | `auto-create` | bool | true | Auto-create database if missing |
| ClickHouse | `weave-python env` | `WF_CLICKHOUSE_REPLICATED` | string | `false` | Enable replication |
| ClickHouse | `weave-python env` | `WF_CLICKHOUSE_REPLICATED_PATH` | string | None | ZooKeeper path for replicated tables |
| ClickHouse | `weave-python env` | `WF_CLICKHOUSE_REPLICATED_CLUSTER` | string | None | Cluster name for replicated tables |
| ClickHouse | `weave-python env` | `WF_CLICKHOUSE_USE_DISTRIBUTED_TABLES` | string | `false` | Enable distributed tables |
| ClickHouse | `weave-python env` | `WF_CLICKHOUSE_CALLS_SHARD_KEY` | string | `trace_id` | Shard key (trace_id, id, or project_id) |
| ClickHouse | `weave-python env` | `WF_CLICKHOUSE_MAX_MEMORY_USAGE` | string | None | Max memory per query |
| ClickHouse | `weave-python env` | `WF_CLICKHOUSE_MAX_EXECUTION_TIME` | string | None | Max query execution time |
| ClickHouse | `weave-python env` | `WF_CLICKHOUSE_ASYNC_INSERT_BUSY_TIMEOUT_MIN_MS` | int | 100 | Async insert min busy timeout (ms) |
| ClickHouse | `weave-python env` | `WF_CLICKHOUSE_ASYNC_INSERT_BUSY_TIMEOUT_MAX_MS` | int | 1000 | Async insert max busy timeout (ms) |
| ClickHouse | `weave-python env` | `WEAVE_TRACE_CLICKHOUSE_USE_ASYNC_INSERT` | string | `true` | Enable async inserts |
| ClickHouse | `weave-python env` | `WF_CLICKHOUSE_DISABLE_LIGHTWEIGHT_UPDATE` | string | `false` | Disable lightweight UPDATE/DELETE |
| **S3-compatible** | `connectors.ConnectionInfo` | `scheme` | string | `s3` | Also: `cw` for CoreWeave |
| S3-compatible | `connectors.ConnectionInfo` | `host` | string | — | Empty for AWS default; set for self-hosted endpoints |
| S3-compatible | `connectors.ConnectionInfo` | `port` | int | — | e.g. 8333 for SeaweedFS, 9000 for MinIO |
| S3-compatible | `connectors.ConnectionInfo`<br>`weave-python env` | `username`<br>`WF_FILE_STORAGE_AWS_ACCESS_KEY_ID` | string | None | AWS Access Key ID |
| S3-compatible | `connectors.ConnectionInfo`<br>`weave-python env` | `password`<br>`WF_FILE_STORAGE_AWS_SECRET_ACCESS_KEY` | string | None | AWS Secret Access Key |
| S3-compatible | `connectors.ConnectionInfo` | `path (bucket)` | string | — | Bucket name + optional sub-path |
| S3-compatible | `connectors.S3QueryParams` | `tls` | bool | varies | Depends on service type detection |
| S3-compatible | `connectors.S3QueryParams` | `forcePathStyle` | bool | varies | false for AWS, true for S3-compat |
| S3-compatible | `connectors.S3QueryParams`<br>`weave-python env` | `region`<br>`WF_FILE_STORAGE_AWS_REGION` | string | `us-west-1` | AWS region override |
| S3-compatible | `weave-python env` | `WF_FILE_STORAGE_URI` | string | None | Storage bucket URI |
| S3-compatible | `weave-python env` | `WF_FILE_STORAGE_AWS_SESSION_TOKEN` | string | None | AWS temporary session token |
| S3-compatible | `weave-python env` | `WF_FILE_STORAGE_AWS_KMS_KEY` | string | None | KMS key ID for encryption |
| **GCS** | `connectors.ConnectionInfo` | `scheme` | string | `gs` | Google Cloud Storage; **`gcs://` is not accepted** |
| GCS | `connectors.ConnectionInfo` | `host (bucket)` | string | — | Bucket name (`gs://<bucket>[/path]`) |
| GCS | `connectors.ConnectionInfo` | `username`/`password` | string | None | Optional SA email + PEM private key; otherwise workload identity / `GOOGLE_APPLICATION_CREDENTIALS` |
| GCS | `weave-python env` | `WF_FILE_STORAGE_URI` | string | None | `gs://<bucket>` |
| **Azure** | `connectors.ConnectionInfo` | `scheme` | string | `az` | Azure Blob; **`azure://` is not accepted** |
| Azure | `connectors.ConnectionInfo` | `host (account)` | string | — | Storage account name (`az://<account>/<container>[/path]`) |
| Azure | `connectors.ConnectionInfo` | `path (container)` | string | — | Container name + optional sub-path |
| Azure | `connectors.ConnectionInfo` | `password` | string | None | Storage account key; falls back to `AZURE_STORAGE_KEY` / ambient identity |
| Azure | `weave-python env` | `WF_FILE_STORAGE_URI` | string | None | `az://<account>/<container>` |
| **Kafka** | `connectors.ConnectionInfo` | `scheme` | string | `kafka` | — |
| Kafka | `connectors.ConnectionInfo`<br>`weave-python env` | `host`<br>`KAFKA_BROKER_HOST` | string | `localhost` | Broker host |
| Kafka | `connectors.ConnectionInfo`<br>`weave-python env` | `port`<br>`KAFKA_BROKER_PORT` | int | 9092 | Broker port |
| Kafka | `connectors.ConnectionInfo`<br>`weave-python env` | `username`<br>`KAFKA_CLIENT_USER` | string | None | SASL_PLAIN username |
| Kafka | `connectors.ConnectionInfo`<br>`weave-python env` | `password`<br>`KAFKA_CLIENT_PASSWORD` | string | None | SASL_PLAIN password |
| Kafka | `connectors.ConnectionInfo` | `path (topic)` | string | — | Topic name (slashes become dots) |
| Kafka | `connectors.KafkaQueryParams` | `consumer_group_id` | string | — | Consumer group ID |
| Kafka | `connectors.KafkaQueryParams` | `min_bytes` | int32 | 1 | Consumer fetch min bytes |
| Kafka | `connectors.KafkaQueryParams` | `max_bytes` | int32 | 10MB | Consumer fetch max bytes |
| Kafka | `connectors.KafkaQueryParams` | `max_wait` | duration | 200ms | Consumer fetch max wait |
| Kafka | `connectors.KafkaQueryParams` | `request_timeout` | duration | 1s | Producer request timeout |
| Kafka | `connectors.KafkaQueryParams` | `linger` | duration | 10ms | Producer linger time |
| Kafka | `connectors.KafkaQueryParams` | `producer_batch_max_bytes` | int32 | 15MB | Producer max batch size |
| Kafka | `connectors.KafkaQueryParams` | `num_partitions` | int | 1 | Topic partition count |
| Kafka | `weave-python env` | `KAFKA_PRODUCER_MAX_BUFFER_SIZE` | string | None | Producer buffer size limit |
| Kafka | `weave-python env` | `KAFKA_PARTITION_BY_PROJECT_ID` | string | `false` | Partition by project ID |

## Managed workload service accounts

Managed Redis, SeaweedFS and ClickHouse Keeper each use a dedicated
Kubernetes ServiceAccount by default. For a W&B resource named `wandb`,
the default instances use these accounts.

| ServiceAccount | Pods | Configuration path |
|---|---|---|
| `wandb-chk` | Keeper | `spec.clickhouse.default.managedClickhouse.keeper.serviceAccount` |
| `wandb-redis` | Standalone Redis, replication and Sentinel | `spec.redis.default.managedRedis.serviceAccount` |
| `wandb-seaweedfs` | Master, volume, filer and S3 gateway | `spec.objectStore.default.managedObjectStore.serviceAccount` |

Each section accepts the same options as Kafka and ClickHouse. The operator
defaults `create` to `true` and `serviceAccountName` to the corresponding
infrastructure resource name. Keeper uses the Keeper installation name.

```yaml
spec:
  redis:
    default:
      managedRedis:
        serviceAccount:
          create: false
          serviceAccountName: existing-cache
  objectStore:
    default:
      managedObjectStore:
        serviceAccount:
          annotations:
            example.com/team: storage
  clickhouse:
    default:
      managedClickhouse:
        keeper:
          serviceAccount:
            serviceAccountName: coordination
```

The operator disables automatic API token mounting on the accounts it creates
for these workloads and grants no additional RBAC. With `create: false`, provide
an existing account in the W&B installation namespace. Cross-namespace supplied
accounts are rejected because the operator does not verify whether the
installation writer may use accounts in another namespace. The operator leaves a
supplied account's settings and annotations untouched. Set
`automountServiceAccountToken: false` on supplied Redis and SeaweedFS accounts
to keep tokens out of their pods. Keeper disables automount directly on its
pods.

Existing pods keep their identities until replaced. If private images rely on
pull secrets from the namespace's default account, configure
`spec.global.imagePullSecrets` before upgrading.

The account lives in the instance namespace, including when that differs from
the W&B namespace. Within a namespace, use distinct account names for each
instance, W&B applications, migrations, MySQL init Jobs and Watchtower,
including when you supply the accounts. The operator removes annotations
you previously configured when you remove their keys from the spec.

Choose `serviceAccountName` and `create` when you first configure the instance.
Their effective values are immutable, including when you restore a removed
key or reattach a detached instance. You can make an omitted default explicit
and edit annotations. ClickHouse server and Keeper accounts are checked
separately. When the support bundle is enabled, its ServiceAccount name is
reserved in the W&B namespace for both created and supplied accounts.

### Checking detach and recovery

With `spec.retentionPolicy.onDelete: detach`, deleting W&B releases the
instances. Each instance still owns its ServiceAccounts. With `purge`, the
instance removes its managed accounts during cleanup. Supplied accounts
remain under their original ownership.

For a test installation, save the original W&B UID **before deletion**.
These examples assume a single installation named `wandb` in namespace
`wandb` with all services in that namespace. Adjust both names and include
any additional instance namespaces when comparing resources.

```sh
previous_uid=$(kubectl -n wandb get weightsandbiases wandb -o jsonpath='{.metadata.uid}')
kubectl -n wandb get redisinstances,objectstoreinstances,clickhouseinstances,bufstreaminstances,mysqlinstances,sa \
  -o custom-columns='KIND:.kind,NAME:.metadata.name,UID:.metadata.uid,OWNER:.metadata.ownerReferences[0].uid,RELEASED:.status.released'
```

Run the inventory command again after deletion. Check for `detach` on each
retained instance, an empty installation owner, and unchanged account UIDs
and instance owners. For each managed MySQL instance, the init Job uses
`<managed-mysql-name>-moco-init` in the W&B namespace, even when the
database runs elsewhere. W&B owns this temporary account. Check that
Kubernetes garbage-collects it after deletion and before recreating W&B.

Follow the [recovery procedure](design/wandb_v2/resource_retention.md#recovery-after-detach)
using the original manifest with the annotation
`weightsandbiases.apps.wandb.com/adopt-from-uid` set to the saved
`previous_uid` value. For example, if `wandb.yaml` contains only the original
W&B CR, this command adds the annotation locally before submitting the CR.

```sh
kubectl -n wandb annotate --local -f wandb.yaml --overwrite \
  "weightsandbiases.apps.wandb.com/adopt-from-uid=${previous_uid:?save the previous UID first}" \
  -o yaml | kubectl -n wandb apply -f -
```

After the replacement becomes ready, compare the
inventory again. The W&B UID should change, while instance and managed
account UIDs stay the same. Verify application data and the
`spec.serviceAccountName` of the new pods.
