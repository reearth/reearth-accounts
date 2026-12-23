# Token issuer configuration

This page is for operators of an accounts deployment. If you write code that calls accounts, start with [Calling the accounts API](api-clients.md).

## Startup check on trusted URLs

The server refuses to start when a URL that it trusts for tokens is not an `https` URL on a DNS name. The check implements ADR-0002 decision 11, items 6 and 7, and runs every time the server reads its configuration, in every build.

The check covers these URLs:

- The issuer of each auth provider. The providers come from `REEARTH_AUTH0_DOMAIN`, `REEARTH_AUTH_ISS`, `REEARTH_ACCOUNTS_CIP_PROJECT_ID`, and each entry of `REEARTH_AUTH`, in that order.
- The `JWKSURI` of each `REEARTH_AUTH` entry that sets one. The server fetches signing keys from this URL instead of from the issuer.
- The issuer of each entry in `REEARTH_ACCOUNTS_SERVICE_CALLERS`.

A URL passes only when all of these are true:

- The scheme is `https`. The scheme is compared after parsing, so `HTTP://` counts as `http`.
- The URL has no user name or password.
- The host is not an IP address, IPv6 included.
- The host has at least one dot, ignoring one trailing dot, and no empty label.
- Every label uses only ASCII letters, digits, and hyphens. Write an internationalized name in its `xn--` form.
- The last label starts with a letter. This rejects numeric forms that some resolvers read as an IPv4 address, such as `127.1` and `127.0.0.0x1`.
- No label is `localhost`. This rejects `localhost`, names under it, and names such as `localhost.localdomain`.

The check looks at the URL, not at the address the name resolves to. A DNS name that resolves to a private address still passes.

When the check fails, the error lists every failing URL by its source, such as `auth provider 2 jwks uri` or `service caller "<client id>" issuer`, with the reason. The provider number follows the order above. The errors from this check never include a user name, password, path, or query.

## Local issuers

A local identity provider, such as a mock OAuth server in Docker Compose, often runs over `http` on a loopback address or a service name. To trust such a provider on a laptop, set `REEARTH_ACCOUNTS_LOCAL_ISSUER=true`. The default is `false`.

With the switch on, a URL that fails the check above still passes when all of these are true:

- The scheme is `http` or `https`.
- The URL has no user name or password.
- The host is one of these:
  - A loopback IP address, such as `127.0.0.1`, any other `127.x.y.z` address, `::1`, or `::ffff:127.0.0.1`. The addresses `0.0.0.0` and `::`, private ranges, link-local addresses, and metadata addresses do not pass.
  - The name `localhost`, in any case, with or without one trailing dot. Names under it, such as `app.localhost`, do not pass.
  - A name with one label that starts with an ASCII letter and uses only ASCII letters, digits, and hyphens, such as `mock-oauth2`. Short numeric forms such as `127.1` do not pass. The names `metadata` and `instance-data` do not pass, because cloud resolvers expand them to the metadata address.

Every other URL must still be an `https` URL on a DNS name. For example, `http://idp.example.com/` and `https://10.0.0.1/` fail with the switch on.

When the switch is off and a failing URL would pass with the switch on, the error says so.

The switch is for a developer machine. Do not set it in a deployed environment:

- The server refuses to start with the switch on when it runs on a managed platform. It detects the platform by a variable that the platform's runtime sets. A single-label host can resolve to a service inside the platform there.

  | Variable | Platform |
  |---|---|
  | `K_SERVICE`, `CLOUD_RUN_JOB`, `CLOUD_RUN_WORKER_POOL` | Cloud Run services, jobs, and worker pools |
  | `KUBERNETES_SERVICE_HOST` | Kubernetes |
  | `GAE_APPLICATION` | App Engine |
  | `AWS_LAMBDA_FUNCTION_NAME` | AWS Lambda |
  | `WEBSITE_SITE_NAME` | Azure App Service |

  The list does not cover every platform, so the refusal is a second guard and not a reason to set the switch anywhere else.
- The server logs a warning at startup whenever the switch is on.
- Only the variable `REEARTH_ACCOUNTS_LOCAL_ISSUER` sets the switch. A value that is not a boolean stops startup.

`REEARTH_DEV`, `REEARTH_ACCOUNTS_DEV`, and `REEARTH_MOCK_AUTH` have no effect on this check, and neither does the build tag. A local setup that runs with `REEARTH_MOCK_AUTH` and a placeholder issuer, such as `http://localhost:8080/`, needs the switch too, or an `https` issuer.

## Registering a service caller

A service caller is an OAuth client that calls accounts with a client credentials token. Accounts accepts such a token only from a client listed in `REEARTH_ACCOUNTS_SERVICE_CALLERS`, and only as the subjects that the entry allows (ADR-0002 decisions 3, 5 and 7).

### The registry entry

`REEARTH_ACCOUNTS_SERVICE_CALLERS` must be a JSON array. An unset or blank variable registers no caller; `null`, an object, a string, or a number stops startup. Each entry is an object with exactly these keys, each written once, in lower case:

```json
[
  {
    "issuer": "https://idp.example.com/",
    "client_id": "abc123",
    "name": "example-app",
    "act_as": ["integration"]
  }
]
```

- `issuer` is the exact `iss` of the client's tokens. It must also be the issuer of a configured auth provider.
- `client_id` is the client ID that the token carries in `azp` or `client_id`. One client ID may appear once per issuer.
- `name` is the name that accounts logs for the client. It must match `^[a-z0-9][a-z0-9-]{0,62}$`.
- `act_as` lists the kinds of subject the client may act for: `"integration"`, `"user"`, or both. The key is required. An empty list, `[]`, registers a client that can only make anonymous calls.

Keys are case-sensitive: `"ACT_AS"` or `"Name"` is an unknown key. The server refuses to start when an entry has a missing, unknown, or repeated key, a duplicate `act_as` value, an invalid `name`, or a repeated `(issuer, client_id)` pair.

**Breaking change.** The earlier shape, `{"issuer","client_id","integration_id"}`, is no longer accepted. An entry with `integration_id` stops startup with an error that names `act_as`. To migrate, replace `integration_id` with `"name"` and `"act_as": ["integration"]`, and make the client send `X-Reearth-Act-As: integration:<integration ID>` on every call.

### The act-as header

A client names the subject of each call with one header:

```
X-Reearth-Act-As: integration:<integration ID>
X-Reearth-Act-As: user:<user ID>
```

With `integration:<id>`, accounts authorizes the call as that integration: the workspaces where the integration is a member, with the integration's role in each. An integration with no memberships is accepted and sees no workspaces.

With `user:<id>`, accounts authorizes the call as that user, on the read list in the next section only. The user must exist and must not be deactivated; otherwise the call gets 401. See "Acting for a user".

A client token without the header is anonymous. It reaches only what the next section lists for anonymous clients.

A Go client that uses the reearthx `servicetoken` package (`github.com/reearth/reearthx/servicetoken`) names the subject on each request's context, and `servicetoken.Transport` sends the header:

```go
subject, err := servicetoken.Integration(integrationID) // or servicetoken.User(userID)
if err != nil {
	return err
}
ctx = servicetoken.WithSubject(ctx, subject)
```

The transport sends the header only with the service token. A request that already carries a user token gets neither, and the transport refuses a request that has both a user token and a subject.

### Migrating

Change a caller in this order. First, make the caller send `X-Reearth-Act-As` on every call. Then change its registry entry. A caller that sends no header becomes anonymous as soon as the new entry is in place, and anonymous calls get 403 on every route and field that is not open to anonymous clients.

### Responses

| Request | Result |
|---|---|
| Client token, registered, `integration:<id>` allowed by `act_as` | Authorized as the integration |
| Client token, no header | Anonymous |
| Client token on a route or field not open to its subject kind | 403 |
| Client token, unregistered or with invalid claims, with or without the header | 401, also when no caller is registered |
| Client token from an unconfigured issuer, with the wrong audience, or expired | 401 |
| Header with a user token or with no token | 401 |
| Header empty, repeated, malformed, or with an unknown kind | 401 |
| Subject kind not in `act_as` | 401 |
| `user:<id>` for a user that does not exist or is deactivated | 401 |
| Header with `REEARTH_MOCK_AUTH` on | 401 |
| User token without the header | Unchanged |

Every REST route under `/api` checks the header, including the routes that read no credentials, such as `GET /api/auth/config` and the password reset routes.

### What a client token can reach

Every REST route and every GraphQL Query or Mutation field is closed to client tokens unless it is listed. A route or field added later is closed until someone opens it. The rule does not depend on whether the operator has a user.

- REST: the table `clientRoutes` in `server/internal/adapter/http/client_routes.go` lists each open route as `"METHOD /path"`, with the path as the route pattern in `router.go`, and the subject kinds it admits. The server refuses to start when a key names a route that does not exist.
- GraphQL: the directive `@client(as: [INTEGRATION])` on a root field opens it to clients acting for an integration, and `USER` in the list opens it to clients acting for a user. A client token without the header may call the `@public` Query fields. It must send a JSON `POST` whose `query` text selects those fields directly at the root of the operation. The server refuses the request with `403` when the operation reaches a public field through a fragment, or when the request carries a persisted-query hash and no query text. No client token may call a `@public` Mutation, so signup, verification, and password reset are closed to client tokens.

To open a route or field, add the table entry or the directive and run `go test ./internal/app -run TestClientSurface -update`. The test writes `server/internal/app/testdata/client_surface.golden`, which lists every open route and field with the kinds it admits. Review the diff of that file with the change. `TestClientSurface_UserReadList` pins the routes and fields open to a client acting for a user to the read list below, and fails without `-update` if anything else admits it.

Today a client acting for an integration may use the workspace routes and fields that a service caller could use before this rule, still limited by the integration's role in each workspace. It may also use the two endpoints in "The acting integration's workspaces". The SCIM token and SCIM config routes stay closed: a client cannot create a workspace credential. The SCIM interactor also refuses these operations to every client call, so they need the user's own token. Signup, verification, password reset, writes to `/users/me`, MFA, account deletion, and login removal are closed to every client token. Permission checks are closed to every client token except one acting for a user, which gets that user's decision. The user directory is closed to a client acting for an integration or for a user.

`GET /api/auth/config` and the `authConfig` query are open to anonymous clients and to clients acting for an integration, so a caller that sends the header on every call can still read the public configuration. They are closed to clients acting for a user. The `@public` queries `findUsersByIDsWithPagination` and `publicUsers` are open to anonymous clients only: the user directory is closed to integrations.

A refused REST call gets `403` with the message `forbidden: this route is not open to client tokens`. A refused GraphQL operation gets HTTP `403` and one error with the code `FORBIDDEN`. The gate checks every root field of the selected operation, including fields inside fragments and behind aliases, and refuses the whole operation before any resolver runs. `__typename` is allowed. The introspection fields are closed to client tokens. A field under `@skip` or `@include` counts as selected whatever the condition, so an operation that names a closed field is refused even when that field would be skipped.

The user-lookup rate limit counts every client call, anonymous, acting for an integration, or acting for a user, against the client, keyed by its issuer and client ID. All replicas of one calling service share a bucket on each accounts instance, whatever their IP addresses, and naming many users or integrations does not give a client more lookups.

A route mounted outside the `/api` REST group does not pass through the gate. A client token on such a route resolves to no user and no operator, so a route that requires authentication answers 401.

### Acting for a user

A client whose registry entry lists `"user"` in `act_as` may send `X-Reearth-Act-As: user:<id>`. Accounts then builds the same operator that user's own token would get, marked as a client call for the whole request. The client may read that user's profile, that user's workspaces and roles, and that user's permission decisions, and nothing else.

| Read list | What the client gets |
|---|---|
| REST `GET /api/users/me` | The user's profile, including the email and the login providers. `?expand=my_workspace` adds the personal workspace. |
| REST `GET /api/workspaces` | With `user_id`, the user's workspaces; `user_id` must be the user, or the call gets 403. With `ids`, `name`, or `alias`, only workspaces the user is a member of; any other workspace is left out (`ids`) or answers 404 (`name`, `alias`). `?expand=members.user` embeds each member's public profile. |
| GraphQL `me` | The user's profile and personal workspace. |
| GraphQL `findByUser`, `findByUserWithPagination` | The user's workspaces with member IDs and roles; `userId` must be the user, or the field returns a permission error. |
| REST `POST /api/permissions/check`, GraphQL `checkPermission` | The user's permission decision. Cerbos decides with the user as the principal but without the user's token, so a policy rule that requires the token (`has(request.auxData.jwt)`) denies it. |

Everywhere on the read list, a client call sees the user's own record as the user would, and sees co-members only as any caller would. Of a co-member, it sees the user ID, the role in each shared workspace, and the user fields marked `PUBLIC` in the schema, such as name, alias, login providers, and profile metadata. It never sees a co-member's email or any other `SELF` or `WORKSPACE` field. Of the user's own workspaces, it sees the metadata that any member sees, such as the description, website, and location, but never the billing email. For a client call, a `WORKSPACE` field reads as `SELF`. No schema field uses `WORKSPACE` today, so this rule guards fields added later.

Every other route and field answers 403: every write, MFA, account deletion, login removal, signup, verification, password reset, `GET /api/auth/config` and `authConfig`, the user directory, `node` and `nodes`, workspace lookups by ID, SCIM, and every workspace write and member change. A Cerbos check made during a client call does not forward the client's token as the user's.

Most of the surface has a second check behind the gate, which refuses a client acting for a user outside the read list also when the gate is bypassed. These have it: the account operations (writes to `/users/me`, MFA, account deletion, login removal), the workspace, member, integration, SCIM, and user administration interactors, the user directory resolvers, the permission check, and the static-key routes `POST /api/users/sync-sso` and `POST /api/users/find-or-create`. The static-key routes refuse every client call. The permission check refuses every client call except one acting for a user. The others accept a user's own token and, where an integration may act, a client acting for an integration. The two operations in "The acting integration's workspaces" accept only a client acting for an integration. Signup, verification, and password reset rely on the gate alone: they take no operator and are open to anonymous callers anyway.

To remove the grant, delete `"user"` from the client's `act_as` in the registry. Its `user:` calls then get 401.

### The acting integration's workspaces

Two endpoints let an app work with the integration it acts for without reading the accounts database. Neither takes an integration ID: the integration is the one in `X-Reearth-Act-As`, so a client cannot read or change another integration's memberships.

Only a client token acting for an integration may call them. Without a token the response is 401. A user's own token gets 401 on REST and an `invalid operator` error on GraphQL. A client token without the header, or acting for a user, gets 403.

To list the workspaces and the integration's role in each:

```
GET /api/integrations/self/workspaces
```

```json
{
  "integration_id": "<integration ID>",
  "workspaces": [{"id": "<workspace ID>", "name": "...", "alias": "...", "role": "writer"}]
}
```

The GraphQL query is `actingIntegration { id workspaces { role workspace { id name alias } } }`. `workspace` shows the same fields as `findByID` does for the integration.

To remove the integration from every workspace it belongs to, for example when the integration is deleted:

```
DELETE /api/integrations/self/workspaces
```

```json
{"removed_workspace_ids": ["<workspace ID>"], "failed_workspace_ids": []}
```

The GraphQL mutation is `leaveAllWorkspaces { removedWorkspaceIds failedWorkspaceIds }`.

Leaving needs membership only, whatever the integration's role. It does not go through the per-workspace permission check, because it only lowers the caller's own access.

Accounts reads the memberships once, then leaves the workspaces one at a time, each in its own transaction, so a call for many workspaces can take a while. When a workspace fails, accounts lists it in `failed_workspace_ids`, continues with the others, and still answers 200. When the caller gives up on the request, accounts stops before the next workspace. A retry is safe, also after a timeout: it removes only the memberships that are left, and when none are left it returns two empty lists. A 5xx means accounts could not read the memberships and changed nothing.

Leave-all removes the memberships that exist when it reads them. A membership added afterwards stays. To delete an integration, first stop adding it to workspaces, then call leave-all again until both lists are empty.

After each leave, accounts reads the workspace again. If the integration is still a member, accounts leaves again, up to three attempts in all, and then lists the workspace in `failed_workspace_ids`. On MongoDB without a replica set, accounts writes without transactions, so a concurrent write to the same workspace can overwrite a leave. The second read does not catch a write that lands after it, so a workspace in `removed_workspace_ids` can still have the integration. Retry the workspaces in `failed_workspace_ids`, and call again until both lists are empty.

### What is logged

The client gate writes one entry for every valid client call it checks: `auth: client call` when the route or field admits it, and `auth: rejected client call` with the reason `not_open_to_client` when it answers 403. An anonymous GraphQL call whose operation is not made only of `@public` fields is refused before the GraphQL handler, with the same 403 and the same single entry. Any other GraphQL request that fails decoding, parsing, validation, or a persisted-query lookup never reaches the gate and gets no verdict entry. Its request log line still names the caller. The verdict entry, every later entry of the request, and the request log line carry these fields, on a 403 too:

- `caller_client_id`: the client ID.
- `caller_name`: the registered name.
- `acting_for`: `integration:<id>`, `user:<id>`, or `none` for an anonymous call.

For a call that acts for a user, the request log line also carries `viewer_id` with the user's ID, and the GraphQL operation span records the user's ID as the end user next to the client attributes.

A call refused with 401 writes one `auth: rejected client call` entry with a `reason` code and `caller_client_id` when the token names a client. A refusal made while reading the token or the header also carries the token's `issuer`. No call is logged both as accepted and as refused.

The request log line of any request made with a client token carries `caller_client_id`, also when the call is refused or the route reads no credentials. No entry contains the token, the raw header value, or an email address.

## Local development

On a laptop, a service can make client calls to accounts with tokens from a local issuer, and every accounts check runs as in a deployed environment (ADR-0002 decision 11). The local issuer is [mock-oauth2-server](https://github.com/navikt/mock-oauth2-server), pinned by version and digest in `docker-compose.dev.yml`. Its config is `server/dev/mock-oauth2/config.json`.

### Set it up

1. Start the mock issuer:

   ```sh
   docker compose -f docker-compose.dev.yml up -d mock-oauth2
   ```

   The issuer is `http://mock-oauth2:8091/accounts-local`. Compose publishes port 8091 on `127.0.0.1` only.

2. Write the keys and the accounts config:

   ```sh
   cd server && make dev-seed
   ```

   The command creates one RSA key for each local client in `server/.dev/service-callers/`, which git ignores. With no `-client` flag, it registers two clients: `cms`, with `act_as` `["integration"]`, and `flow`, with `act_as` `["integration", "user"]`, so a laptop can make a call that acts for an integration and a call that acts for a user. To register other clients, pass each one as a flag, such as `make dev-seed ARGS='-client cms=integration -client my-service=integration,user'`. Any `-client` flag replaces the two defaults, so name every client that you need. A second run keeps the existing keys. To replace them, run `make dev-seed ARGS=-rotate`.

3. Load the accounts config. The command writes `server/.dev/service-callers/accounts.env`, which sets three variables: `REEARTH_ACCOUNTS_LOCAL_ISSUER=true`, `REEARTH_AUTH` with one entry for the mock issuer, and `REEARTH_ACCOUNTS_SERVICE_CALLERS` with one entry for each client.
   - `reearth-accounts-dev` in `docker-compose.dev.yml` loads this file after `server/.env.docker` on every start once the file exists. The optional `env_file` entry needs Docker Compose 2.24 or later.
   - Accounts adds `REEARTH_AUTH` entries after the providers that the Auth0, `REEARTH_AUTH_ISS`, and CIP variables configure, so the mock issuer is added to those providers and does not replace them. A `REEARTH_AUTH` value in `.env.docker` is replaced by the one in this file.
   - For a server that runs on the host, load the file into the shell first, such as `set -a; . ./.dev/service-callers/accounts.env; set +a`. That server fetches the mock's keys by its service name, so the host also needs the hosts-file line in [Use one issuer URL](#use-one-issuer-url).
   - To turn the local issuer off, delete `server/.dev/service-callers/accounts.env` and restart accounts.

4. Turn off `REEARTH_MOCK_AUTH`. Mock auth skips token validation and has no client path, so accounts refuses every client call while it is on (decision 11.9).

5. Configure each calling service with the `servicetoken` settings that the command prints: the token URL, the client ID, the audience, and the key file. `servicetoken.Config.Key` takes a parsed key, so the service reads the key file and passes its bytes to `servicetoken.ParsePrivateKeyPEM`. A service that runs in a container mounts the key file read-only.

### Use one issuer URL

The mock builds the `iss` claim from the host of the token request, and accounts compares `iss` exactly. Accounts and every caller must therefore reach the mock as `http://mock-oauth2:8091`. A token fetched through another host name, such as `localhost`, gets `401`.

Accounts, or a caller, that runs outside compose needs this line in its hosts file:

```
127.0.0.1 mock-oauth2
```

### What the local path tests

The mock gives a client credentials token the same claims as a deployed issuer: `sub` is `<client ID>@clients`, `azp` is the client ID, `gty` is `client-credentials`, and `aud` is the requested audience. The token has no `email` and lasts one hour. An authorization code login on the same issuer gives a user token with `email` and no `gty`, which accounts treats as a user token.

The other grant types that the mock offers (`password`, `urn:ietf:params:oauth:grant-type:jwt-bearer`, `refresh_token`, and token exchange) are not mapped in the config. The mock gives them a token whose `sub` the requester chooses (or no `sub` for `refresh_token`), with no `aud`, `azp`, `gty`, or `email`. Accounts refuses these tokens with `401` on the client path and on the user path, because they have no `aud`.

The local path does not test the identity provider's check of the client assertion. The mock accepts any assertion, so any process on the laptop that reaches port 8091 can get a client token for any local client. It can also get an authorization code user token, whose `sub` is `local-user`, and tokens with a `sub` it chooses from the unmapped grant types. Accounts does not accept those tokens today only because they have no `aud`. For these reasons, compose publishes the mock on `127.0.0.1` only, and accounts trusts the mock only with `REEARTH_ACCOUNTS_LOCAL_ISSUER` (ADR-0002, accepted risk 6).

The keys are for development only. Never register them, or the mock issuer, in a deployed environment. A deployed server refuses the mock issuer. The issuer is an `http` URL on a single-label host, which passes only with `REEARTH_ACCOUNTS_LOCAL_ISSUER`, and the server refuses that switch on the managed platforms listed in [Local issuers](#local-issuers).

`make test-integration` runs `TestLocalIssuer`, which starts the pinned image with this config and checks the token shape, a call that acts for an integration, a call that acts for a user and its refusal for a client without `user` in `act_as`, the refusal without the switch, the refusal of a token fetched through another host name, a user token that is accepted as its user without `X-Reearth-Act-As` and refused with it, and the refusal of tokens from the unmapped grant types.
