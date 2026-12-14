# Azure Cosmos DB for MongoDB (RU)

Cosmos DB for MongoDB exposes a MongoDB-compatible endpoint. Meteor and WeKan
can connect directly with a MongoDB driver. FerretDB v1 also has a generic wire
proxy that can be tried with this endpoint. Live Cosmos DB testing with
FerretDB and WeKan is pending.

This guide uses the request-unit (RU) service. Azure DocumentDB, formerly
Cosmos DB for MongoDB vCore, is a separate service with its own connection
strings. Cosmos DB for NoSQL uses a separate API.
[Microsoft's Azure DocumentDB overview](https://learn.microsoft.com/azure/cosmos-db/mongodb/vcore/introduction)

## Connect Meteor or WeKan directly

1. In the Azure portal, open the Cosmos DB for MongoDB account and copy its
   MongoDB connection string. Allow the application host or container network
   to reach the account endpoint, typically `ACCOUNT.mongo.cosmos.azure.com:10255`.
2. Set `MONGO_URL` to that URI with your application database in the path.
   Keep the portal's TLS, authentication and driver options, including the
   exact `appName` if present. If adding a database changes the URI's default
   authentication database, include the correct `authSource` explicitly.
   URL-encode credentials when assembling a URI.
3. Set `METEOR_REACTIVITY_ORDER=polling` and leave `MONGO_OPLOG_URL` unset.
   [Meteor observer configuration](https://docs.meteor.com/performance/change-streams-observer-driver)

For WeKan Compose, copy the settings from the commented Cosmos DB example
in [docker-compose.yml](https://github.com/wekan/wekan/blob/main/docker-compose.yml)
into an untracked `.env` file:

```dotenv
FERRETDB_REPLICAS=0
WEKAN_MONGO_URL='mongodb://ACCOUNT:URL_ENCODED_PASSWORD@ACCOUNT.mongo.cosmos.azure.com:10255/wekan?authSource=admin&tls=true&replicaSet=globaldb&retryWrites=false&maxIdleTimeMS=120000&appName=@ACCOUNT@'
WEKAN_MONGO_OPLOG_URL=
WEKAN_REACTIVITY=polling
```

The example shows the usual account-name and key URI. Use the actual host,
authentication settings, and options from the portal for your account.
Start WeKan with `docker compose up -d wekan`.
[Microsoft's connection-string guide](https://learn.microsoft.com/azure/cosmos-db/mongodb/connect-account)

## Try FerretDB in proxy mode

Use the Cosmos DB hostname and port from the portal. Give FerretDB a PEM CA
bundle that trusts the upstream certificate. For example, on a Debian host
with the system CA bundle installed:

```sh
ferretdb --mode=proxy \
  --listen-addr=127.0.0.1:27017 \
  --proxy-addr=ACCOUNT.mongo.cosmos.azure.com:10255 \
  --proxy-tls-ca-file=/etc/ssl/certs/ca-certificates.crt
```

Point the MongoDB client at the FerretDB listener, use `directConnection=true`
to keep the connection on the proxy, and retain the Cosmos DB credentials,
authentication options and exact `appName`. The upstream connection uses TLS.
For a TLS-enabled client-to-proxy connection, configure the separate
[listener TLS flags](configuration/flags.md) and give the client the listener's
CA. Proxy mode forwards MongoDB wire commands and starts without local storage.

## Compatibility and verification

- Cosmos DB defines the available CRUD operations, indexes and aggregations.
  Use Microsoft's [MongoDB 6.0 compatibility matrix](https://learn.microsoft.com/azure/cosmos-db/mongodb/feature-support-60)
  for a 6.0 account, or the matrix matching your account version.
- Cosmos DB's change streams omit hard-delete events and the `operationType`
  field. Use polling for Meteor publications, including on reconnect.
  [Microsoft's change-stream limitations](https://learn.microsoft.com/azure/cosmos-db/mongodb/change-streams#current-limitations)
- The FerretDB local vector engine and Amazon DocumentDB vector translation
  do not apply to a Cosmos DB upstream. Queries forwarded in proxy mode use the
  capabilities of the target service.

Before switching an existing WeKan installation, use a disposable database
on the target account to check startup index creation, board and card CRUD,
and insert, update and delete delivery to an open subscription through
polling. If evaluating the proxy, repeat the same checks through its listener.
The [WeKan database matrix](https://github.com/wekan/wekan/blob/main/docs/Databases/Supported.md)
tracks the configurations that passed live checks.
