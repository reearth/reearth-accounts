# Switching the database backend to PostgreSQL

Use this runbook before you point a deployment of reearth-accounts at PostgreSQL, by setting `REEARTH_ACCOUNTS_DB` to a `postgres://` URL or `REEARTH_ACCOUNTS_DB_DRIVER` to `postgres`. It implements [ADR-0003](../adr/0003-personal-data-protection.md) decision 5.

The rule is: accounts does not switch to PostgreSQL in an environment where another service still reads its MongoDB.

## Why the rule exists

Some services read users and workspaces straight from the accounts MongoDB instead of calling the accounts API. After the switch, accounts writes only to PostgreSQL. Those services keep reading the MongoDB, and nothing fails:

- A new user or workspace does not exist for them.
- A member who was removed, or whose role was lowered, keeps the old access in them.
- A deactivated user still passes their user lookup.

No error or log line shows the difference. The only safe order is to remove every reader first.

## Check for readers

Do this for each environment, on the day of the switch. A reader is any service or job other than accounts that can open the accounts MongoDB.

1. List the services and jobs whose configuration names the accounts database. These settings carry the name today:

	| Service | Setting |
	|---|---|
	| CMS | `REEARTH_CMS_DB_ACCOUNT` |
	| Flow | `REEARTH_FLOW_DB_ACCOUNT` |
	| Visualizer, and services built on its server | `REEARTH_DB_ACCOUNT` |
	| Dashboard | `REEARTH_DASHBOARD_ACCOUNT_DB_NAME` |
	| Batch and reporting jobs | A setting that holds the accounts database name |

	A service that imports reearthx `accountmongo`, or `server/pkg/infrastructure` from this repository, is a reader even when the setting is left at its default.

2. List the MongoDB users and roles that have any privilege on the accounts database. The only ones allowed are those of accounts itself: the API, the admin API, and the migration job.

3. If either list names anything else, stop. The environment is not ready.

## Remove a reader

1. Change the service so that every read and write of users and workspaces goes through the accounts API. [Calling the accounts API](../api-clients.md) says which credential to send. Forward the user's token where a user started the request, and use a client token where none did.
2. Deploy the service, and confirm that the new revision serves traffic.
3. Remove the accounts database name from the service's configuration.
4. Remove every privilege on the accounts database from the service's MongoDB role.
5. Watch the service for authorization errors from MongoDB for at least one day. An error means a code path still reads the database.

Until a reader is removed, limit its MongoDB role on the accounts database to `find` on the collections it reads. That is the interim control of the same ADR decision. It does not make the switch safe.

## Switch

Switch only when the check finds no reader in the environment. Record in the change description which services you checked and how. Keep the MongoDB data until every environment has switched and no rollback is planned.

## If a reader is found after the switch

Treat it as an access-control incident. The reader may be granting access that accounts has removed.

1. Stop the reader, or point accounts back at MongoDB if no write has reached PostgreSQL that MongoDB lacks.
2. Compare memberships changed since the switch with what the reader served.
3. Remove the reader as described above before you switch again.
