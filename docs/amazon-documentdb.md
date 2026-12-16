# Amazon DocumentDB 8.0

FerretDB v1.123.0 and later can forward MongoDB wire traffic to an existing
Amazon DocumentDB 8.0 cluster. In this mode, the application authenticates
with DocumentDB and AWS stores and queries the data. FerretDB opens an upstream
connection for each client connection and starts without a local storage
backend. The PostgreSQL DocumentDB extension used with FerretDB 2 is a
separate database option.

## Configure the proxy

1. Use the **cluster endpoint** of an Amazon DocumentDB 8.0 cluster. Run
   FerretDB in a network that can resolve that hostname and connect to
   the cluster on TCP port 27017. Allow access in the cluster's security
   group from the proxy host or container network.
2. Download the [AWS global CA bundle](https://truststore.pki.rds.amazonaws.com/global/global-bundle.pem)
   to a path readable by the FerretDB process. FerretDB verifies the upstream
   certificate and hostname. Use the cluster hostname in the upstream address.
3. Start the proxy. This example keeps the application listener on loopback.

```sh
ferretdb --mode=proxy \
  --listen-addr=127.0.0.1:27017 \
  --proxy-addr=CLUSTER_ENDPOINT:27017 \
  --proxy-tls-ca-file=/path/to/global-bundle.pem
```

Connect a MongoDB-compatible client to **FerretDB** using DocumentDB credentials.
Use `directConnection=true` to keep the driver on the proxy endpoint. The URI
below assumes the user authenticates against `admin`. URL-encode credentials
embedded in a URI.

```sh
mongosh 'mongodb://127.0.0.1:27017/wekan?authSource=admin&directConnection=true&retryWrites=false' \
  --username DOCUMENTDB_USER
```

Run `db.runCommand({ ping: 1 })` in the shell to check the connection. For a
client on another host, configure the [FerretDB listener TLS flags](configuration/flags.md)
and client trust separately from the proxy's AWS CA bundle.

[Connect to Amazon DocumentDB](https://docs.aws.amazon.com/documentdb/latest/devguide/connect-docdb.html)

## WeKan and Docker Compose

[WeKan's Compose file](https://github.com/wekan/wekan/blob/main/docker-compose.yml)
contains a commented `ferretdb-documentdb` service. Enable it and place
`global-bundle.pem` next to the file. Set the following values in WeKan's
untracked `.env` file:

```dotenv
DOCUMENTDB_ENDPOINT=CLUSTER_ENDPOINT:27017
FERRETDB_REPLICAS=0
WEKAN_MONGO_URL=mongodb://USER:PASSWORD@ferretdb-documentdb:27017/wekan?authSource=admin&directConnection=true&retryWrites=false
WEKAN_MONGO_OPLOG_URL=
WEKAN_REACTIVITY=polling
```

Start the services with `docker compose up -d ferretdb-documentdb wekan`.
For a proxy deployed separately, set WeKan's `MONGO_URL` to the proxy URI and
use polling reactivity as shown in the Compose configuration.

## What works through the proxy

| Feature | Behavior |
| --- | --- |
| Reads, writes, indexes, aggregation and transactions | The proxy forwards the MongoDB commands. The [AWS API matrix](https://docs.aws.amazon.com/documentdb/latest/devguide/mongo-apis.html) and [transaction limits](https://docs.aws.amazon.com/documentdb/latest/devguide/transactions.html) describe what the upstream supports. |
| Vector search | DocumentDB 8.0 handles `$vectorSearch`. Create a named HNSW index with AWS `createIndexes` or send a supported MongoDB `createSearchIndexes` request through the proxy. See [vector queries and tenant isolation](vector-search.md). |
| Change streams | DocumentDB 8.0 supports change streams after you [enable them for the relevant collections](https://docs.aws.amazon.com/documentdb/latest/devguide/change_streams.html). The proxy forwards cursor operations. Meteor subscription recovery after a disconnect remains unverified. Meteor reopens from a token with `startAfter`, which is absent from the [AWS stage reference](https://docs.aws.amazon.com/documentdb/latest/devguide/changeStream.html). |
| Oplog tailing | Amazon DocumentDB does not expose MongoDB's oplog. Leave `MONGO_OPLOG_URL` empty. |
| Retryable writes | The example uses `retryWrites=false` across the 8.0 series. AWS supports [retryable writes](https://docs.aws.amazon.com/documentdb/latest/devguide/retryable-writes.html) starting with 8.0.2, subject to its operation and driver requirements. |
| Elastic clusters | AWS lists vector search and change streams for [instance-based clusters](https://docs.aws.amazon.com/documentdb/latest/devguide/docdb-engine-version-supportability.html). This guide targets an instance-based 8.0 cluster. |

Use the [AWS functional differences guide](https://docs.aws.amazon.com/documentdb/latest/devguide/functional-differences.html)
when migrating an application from MongoDB.

## Testing

From the FerretDB repository, run the proxy tests with:

```sh
./build.sh test-proxy
```

The mock TLS endpoint verifies upstream CA trust and a wire-protocol round trip.
The suite covers vector query conversion inside `explain` for both proxy
modes using a mock TLS upstream. It also exercises DocumentDB 5.0 vector
query translation, including
BSON values passed through unchanged outside the translated stage in both
regular and debug builds. Proxy response logging reads the status directly
from raw BSON so it can forward fields supported only by the upstream. The 8.0
configuration uses native AWS syntax. If a client sends BSON subtype 9
query vectors, add `--proxy-documentdb8` to the proxy command so FerretDB
converts them to AWS numeric arrays. Use only one DocumentDB translation
mode at a time.

### Meteor reconnect probe

Use an existing, disposable database and enable change streams for its
`reconnect_items` collection. Export `TEST_DOCUMENTDB_MONGO_URL` with that
database in the URI path, using the upstream hostname and authentication
options such as `authSource=admin`. Include `retryWrites=false` for
DocumentDB. Set `TEST_DOCUMENTDB_CA_FILE` to the AWS CA bundle.

```sh
TEST_DOCUMENTDB_CA_FILE=/path/to/global-bundle.pem ./build.sh test-meteor
```

The test starts a local FerretDB proxy with upstream TLS and a Meteor fixture
with its native change-stream observer. It interrupts only the observer's
MongoDB connection and checks that the existing DDP subscription catches up
with an insert, update, and delete. The test removes its own documents from
the target collection when it exits. Use the same command with the
DocumentDB variables unset to test a disposable local FerretDB instance.

[LocalStack's DocumentDB emulation](https://docs.localstack.cloud/aws/services/docdb/)
uses MongoDB for storage. Use it for local connectivity and basic CRUD tests.
For AWS-specific behavior, test against a live DocumentDB 8.0 cluster. Check
CRUD, application indexes and vector queries with a disposable database before
switching an existing deployment. If evaluating Meteor change streams, verify
that an existing subscription catches up with writes made during an interrupted
connection. The [WeKan database matrix](https://github.com/wekan/wekan/blob/main/docs/Databases/Supported.md)
tracks live WeKan checks.
