# Calling the accounts API

This guide is for teams whose code calls the accounts API: a product service, a background job, an integration, or a CLI. It tells you which credential to send, how a client is registered, what each credential can reach, and what the errors mean. The design is in [ADR-0002](adr/0002-service-callers.md). Operator details, such as the startup checks and the log fields, are in [Token issuer configuration](service-callers.md).

Accounts decides on two things only: who the token proves, and what that subject may do. It never checks which environment a call comes from. Everything below is described in those terms: a user token, a client token, the client's registration, the `X-Reearth-Act-As` header, and roles.

The API has two surfaces. GraphQL is `POST /api/graphql`. REST is every other route under `/api`.

## Pick the credential

Ask who stands behind the request. The answer picks the credential.

| Who stands behind the request | Send | Accounts authorizes the call as |
|---|---|---|
| A signed-in user who started it, in a web app, an API, or a CLI | The user's own access token | That user |
| No user: a background job or an integration's work | Your client token and `X-Reearth-Act-As: integration:<integration ID>` | The integration, with its role in each workspace it belongs to |
| A user who is not present, such as a job that a storage event starts | Your client token and `X-Reearth-Act-As: user:<user ID>` | That user, on a short read list only, and only if your client has the grant |
| Nobody, for a public page | No token, or your client token without the header | Anonymous: public queries only |

Two rules hold for every request:

- A request carries a user token or a client token, never both.
- `X-Reearth-Act-As` goes only with a client token. A user token with the header gets `401`.

### Forward the user's token when a user started the request

If a signed-in user started the request, pass that user's access token to accounts unchanged:

```sh
curl -H "Authorization: Bearer $USER_TOKEN" "$ACCOUNTS/api/users/me"
```

This needs no registration in accounts. Accounts finds the user by the token's `sub`. A valid token whose `sub` has no account gets `401` until the user signs up, for example through the `signupOIDC` mutation.

Do not attach `X-Reearth-Act-As` to a forwarded user token. Do not send a user ID in place of the token. Accounts never accepts a user ID as proof of a user.

### Use a client token when no user is behind the request

A client token is an OAuth access token that your service gets with the client credentials grant. Your service proves itself to the identity provider with a private key (`private_key_jwt`, RFC 7523), not a client secret. Accounts accepts the token only from a registered client, and only as the subjects that its registration allows.

Most work without a user acts for an integration. Acting for a user who is not present is a rare grant for a case where no user token can exist. Ask for it only when you cannot record the user's token or identity while the user is present.

### Give a CLI a user token

A person at a CLI signs in to the identity provider with the device authorization flow (RFC 8628). The CLI stores the access token and a rotating refresh token, and it sends the access token as in [Forward the user's token](#forward-the-users-token-when-a-user-started-the-request).

Do not give a CLI, an agent, or a CI job your service's client key, and do not copy a user token into one. ADR-0002 decision 9 plans restricted keys for agents and CI jobs. Accounts does not offer them yet.

## Register a client

The deployment's configuration registers each client in `REEARTH_ACCOUNTS_SERVICE_CALLERS`. Ask the deployment's operator for an entry. Each entry has four fields:

```json
{
  "issuer": "https://idp.example.com/",
  "client_id": "abc123",
  "name": "example-app",
  "act_as": ["integration"]
}
```

| Field | Meaning |
|---|---|
| `issuer` | The exact `iss` of your tokens, byte for byte, trailing slash included. It must also be the issuer of an auth provider that accounts trusts. |
| `client_id` | The client ID that your token carries in `azp` or `client_id`. |
| `name` | The name that accounts writes in its logs for your client. It matches `^[a-z0-9][a-z0-9-]{0,62}$`. |
| `act_as` | What your client may act for: `"integration"`, `"user"`, both, or `[]` for anonymous calls only. |

The identity provider side needs these, in the provider's own terms:

- A client that uses the client credentials grant and authenticates with `private_key_jwt`.
- A grant for the accounts audience only.
- The private key, stored where only your service can read it.

Accounts stores no secret for your client. It checks your token against the issuer's published signing keys.

## Get a client token

Your token request is a form `POST` to the identity provider's token endpoint:

| Form field | Value |
|---|---|
| `grant_type` | `client_credentials` |
| `client_id` | Your client ID |
| `audience` | The accounts audience |
| `client_assertion_type` | `urn:ietf:params:oauth:client-assertion-type:jwt-bearer` |
| `client_assertion` | A JWT that you sign with your private key: `iss` and `sub` are your client ID, `aud` is the token endpoint URL, `exp` is a few minutes ahead, and `jti` is random |

Accounts first checks the token as it checks any token. `iss` must exactly match a trusted issuer, the signature must verify against that issuer's keys, the audience must be the accounts audience, and the token must not be expired.

Accounts treats the token as a client token when `gty` is `client-credentials` or `sub` ends in `@clients`. A client token then passes only when all of these are true:

- `sub` is `<client ID>@clients` or `<client ID>`.
- The token's `email` is absent or empty.
- The pair of `iss` and client ID is registered.

Fetch a token on the first call that needs one, keep it in memory until shortly before it expires, and reuse it. Identity providers can meter client tokens.

### From Go

The `servicetoken` package in this repository (`server/pkg/servicetoken`) fetches, caches, and sends the token for you:

```go
key, err := servicetoken.ParsePrivateKeyPEM(pemBytes)
if err != nil {
	return err
}
src, err := servicetoken.New(servicetoken.Config{
	TokenURL: tokenURL,
	ClientID: clientID,
	Audience: audience,
	Key:      key,
})
if err != nil {
	return err
}
client := &http.Client{Transport: &servicetoken.Transport{Source: src}}

ctx = servicetoken.WithActAs(ctx, servicetoken.IntegrationSubject(integrationID))
req, _ := http.NewRequestWithContext(ctx, http.MethodGet, accountsURL+"/api/integrations/self/workspaces", nil)
res, err := client.Do(req)
```

The transport adds `Authorization: Bearer` and `X-Reearth-Act-As`. It leaves a request that already carries an `Authorization` header untouched, so a forwarded user token never gets the act-as header.

### From a shell

This function signs the assertion with `openssl` and prints the access token:

```sh
b64url() { openssl base64 -A | tr '+/' '-_' | tr -d '='; }

client_token() { # token_url client_id key_file audience
	local now head body unsigned sig
	now=$(date +%s)
	head=$(printf '{"alg":"RS256","typ":"JWT"}' | b64url)
	body=$(printf '{"iss":"%s","sub":"%s","aud":"%s","iat":%d,"exp":%d,"jti":"%s"}' \
		"$2" "$2" "$1" "$now" "$((now + 300))" "$(openssl rand -hex 16)" | b64url)
	unsigned="$head.$body"
	sig=$(printf '%s' "$unsigned" | openssl dgst -sha256 -sign "$3" | b64url)
	curl -sS -X POST "$1" \
		-d grant_type=client_credentials -d client_id="$2" -d audience="$4" \
		-d client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer \
		-d client_assertion="$unsigned.$sig" |
		python3 -c 'import json,sys; print(json.load(sys.stdin)["access_token"])'
}
```

## Call accounts with a client token

Name the subject of every call in `X-Reearth-Act-As`:

```
X-Reearth-Act-As: integration:<integration ID>
X-Reearth-Act-As: user:<user ID>
```

IDs are the 26-character lowercase IDs that accounts returns. The kind is lowercase. Send the header once per request.

### Act for an integration

With `integration:<id>`, accounts authorizes the call as that integration: the workspaces where it is a member, with its role in each. An integration with no memberships is accepted and sees no workspaces.

To list the integration's workspaces and its role in each:

```sh
curl -H "Authorization: Bearer $CLIENT_TOKEN" \
	-H "X-Reearth-Act-As: integration:$INTEGRATION_ID" \
	"$ACCOUNTS/api/integrations/self/workspaces"
```

```json
{
  "integration_id": "<integration ID>",
  "workspaces": [{"id": "<workspace ID>", "name": "...", "alias": "...", "role": "writer"}]
}
```

The GraphQL form is `actingIntegration { id workspaces { role workspace { id name alias } } }`:

```sh
curl -H "Authorization: Bearer $CLIENT_TOKEN" \
	-H "X-Reearth-Act-As: integration:$INTEGRATION_ID" \
	-H 'Content-Type: application/json' \
	-d '{"query":"{ actingIntegration { id workspaces { role workspace { id name } } } }"}' \
	"$ACCOUNTS/api/graphql"
```

To remove the integration from every workspace, for example when the integration is deleted, call `DELETE /api/integrations/self/workspaces` or the `leaveAllWorkspaces` mutation. The answer lists `removed_workspace_ids` and `failed_workspace_ids`. A retry is safe. Call again until both lists are empty. [The acting integration's workspaces](service-callers.md#the-acting-integrations-workspaces) has the details.

Neither endpoint takes an integration ID. They work on the integration in the header, so a client cannot read or change another integration's memberships.

### Act for a user who is not present

With `user:<id>`, accounts authorizes the call as that user, but only on the read list:

| Route or field | What you get |
|---|---|
| REST `GET /api/users/me` | The user's profile. `?expand=my_workspace` adds the personal workspace. |
| REST `GET /api/workspaces?user_id=<user ID>` | The user's workspaces. `user_id` must be the same user, or the call gets `403`. With `ids`, `name`, or `alias` instead, you get only workspaces that the user belongs to. |
| GraphQL `me` | The user's profile and personal workspace. |
| GraphQL `findByUser`, `findByUserWithPagination` | The user's workspaces with member IDs and roles. `userId` must be the same user. |
| REST `POST /api/permissions/check`, GraphQL `checkPermission` | The user's permission decision: whether that user may take the action. The decision is always for the user in the header, and it is made without the user's token, so a policy rule that requires the token denies it. |

```sh
curl -H "Authorization: Bearer $CLIENT_TOKEN" \
	-H "X-Reearth-Act-As: user:$USER_ID" \
	"$ACCOUNTS/api/users/me"
```

The user must exist and must not be deactivated, or the call gets `401`. Every other route and field answers `403`. Of other members of the user's workspaces, you see only the public fields that any caller sees, never their email.

### Call without the header

A client token without `X-Reearth-Act-As` is anonymous. It reaches `GET /api/auth/config` and the public GraphQL queries listed in [What a client token can reach](#what-a-client-token-can-reach). It can call no mutation.

For a public page, read `publicWorkspace(id:)` or `publicWorkspace(alias:)` and `publicUsers(ids:)`. They return a workspace's profile, its member counts, and the user ID, name, alias and photo of each member or user, never a role or an email. `publicUsers` takes at most 100 IDs and leaves out unknown IDs. Both queries count as user lookups (see [Rate limits](#rate-limits)).

An anonymous GraphQL operation must select the public fields directly at the top level. If a fragment or `__typename` is at the top level, accounts refuses the operation, even when it selects only public fields. A client token without the header gets `403`. A request with no token gets `401`.

## Run it on a laptop

On a laptop, a local issuer gives your service real client tokens, and accounts runs every check that it runs in a deployed environment. The issuer is [mock-oauth2-server](https://github.com/navikt/mock-oauth2-server), defined as the `mock-oauth2` service in `docker-compose.dev.yml`.

1. Start the issuer:

	```sh
	docker compose -f docker-compose.dev.yml up -d mock-oauth2
	```

2. Write the keys and the accounts configuration:

	```sh
	cd server && make dev-seed ARGS='-client my-service=integration'
	```

	The seed step writes one RSA key for each client to `server/.dev/service-callers/`, which git ignores. It also writes `accounts.env` there and prints each client's token URL, client ID, audience, and key file.

3. Start accounts with `accounts.env` loaded and `REEARTH_MOCK_AUTH` off. The `reearth-accounts-dev` compose service loads the file on start. For a server that runs on the host, load it into the shell first:

	```sh
	set -a; . ./.dev/service-callers/accounts.env; set +a
	```

	The file sets `REEARTH_ACCOUNTS_LOCAL_ISSUER=true`, adds the issuer to `REEARTH_AUTH`, and registers each client in `REEARTH_ACCOUNTS_SERVICE_CALLERS`.

4. Make your service and accounts reach the issuer by the same host name. The issuer puts the host of the token request into `iss`, and accounts compares `iss` exactly. By default the issuer is `http://mock-oauth2:8091/accounts-local`, so a process outside compose needs `127.0.0.1 mock-oauth2` in its hosts file. If accounts and every caller run on the host, seed with `ARGS='-host localhost -client my-service=integration'` instead. The issuer is then `http://localhost:8091/accounts-local`, and no hosts-file line is needed.

5. Configure your service with the printed settings. To get a token from a shell, use the `client_token` function from [From a shell](#from-a-shell) with the key file that the seed step printed:

	```sh
	ACCOUNTS=http://localhost:8090
	ISSUER=http://mock-oauth2:8091/accounts-local   # with -host localhost: http://localhost:8091/accounts-local
	KEY_FILE=.dev/service-callers/my-service.key    # relative to server/
	CLIENT_TOKEN=$(client_token "$ISSUER/token" my-service "$KEY_FILE" reearth-accounts-local)
	```

To make calls as a user, get a user token from the same issuer. The issuer signs in a fixed user, `local-user`, without a login page:

```sh
code=$(curl -sS -o /dev/null -w '%{redirect_url}' \
	"$ISSUER/authorize?client_id=local-web&response_type=code&scope=openid&state=s&nonce=n&redirect_uri=http://localhost/callback" |
	sed -E 's/.*[?&]code=([^&]+).*/\1/')
USER_TOKEN=$(curl -sS -X POST "$ISSUER/token" \
	-d grant_type=authorization_code -d code="$code" -d client_id=local-web \
	-d redirect_uri=http://localhost/callback -d audience=reearth-accounts-local |
	python3 -c 'import json,sys; print(json.load(sys.stdin)["access_token"])')
```

The first time, create the account for that token:

```sh
curl -H "Authorization: Bearer $USER_TOKEN" -H 'Content-Type: application/json' \
	-d '{"query":"mutation { signupOIDC(input: {name: \"Local User\", email: \"local-user@example.com\", sub: \"local-user\"}) { user { id } } }"}' \
	"$ACCOUNTS/api/graphql"
```

`signupOIDC` needs the `self` and `owner` roles in the database. On an empty database it fails with `not found`.

To give an integration a workspace to act in, add it with the user token. The user's personal workspace ID is `my_workspace_id` in `GET /api/users/me`:

```sh
curl -H "Authorization: Bearer $USER_TOKEN" -H 'Content-Type: application/json' \
	-d "{\"query\":\"mutation { addIntegrationToWorkspace(input: {workspaceId: \\\"$WORKSPACE_ID\\\", integrationId: \\\"$INTEGRATION_ID\\\", role: writer}) { workspace { id } } }\"}" \
	"$ACCOUNTS/api/graphql"
```

### Why the local issuer is refused in a deployment

`REEARTH_ACCOUNTS_LOCAL_ISSUER=true` lets accounts trust an `http` issuer on a loopback address or a single-label host such as `mock-oauth2`. Without it, accounts refuses to start unless every issuer is an `https` URL on a DNS name.

The switch is for a developer machine only:

- Accounts refuses to start with the switch on when it runs on Cloud Run or Kubernetes. On those platforms, a single-label host resolves to a service inside the cluster.
- The mock issuer does not check the client assertion. Any process that reaches port 8091 can get a token for any local client. Compose publishes the port on `127.0.0.1` only.
- The seeded keys are for development only. Never register them, or the mock issuer, in a deployment.

The local path tests your token request and every accounts check. It does not test the identity provider's check of your assertion.

## Policy acceptance

Accounts records which legal policy versions each user has accepted. The design is in [ADR-0004](adr/0004-policy-acceptance.md). A product backend can read the user's pending policies. To accept, the user's browser calls accounts directly.

Three fields on `Me` hold the user's policy state:

| Field | Type | Content |
|---|---|---|
| `pendingPolicies` | `[PolicyVersion!]!` | The current versions that the user must accept. |
| `upcomingPolicies` | `[PolicyVersion!]!` | The versions that take effect later, one for each type. |
| `policyAcceptances` | `[PolicyAcceptance!]!` | The highest version that the user accepted, for each type. |

A `PolicyVersion` has `type`, `version`, `title`, `url`, `effectiveDate`, and `required`. The `title` and `url` are in the user's language. The `url` can be `null`. A `PolicyAcceptance` has `type`, `version`, and `acceptedAt`.

The mutation `acceptPolicies(input: [PolicyAcceptanceInput!]!)` records an acceptance. Each input item is `{type, version}`. The payload has `me`, so you can read the new policy state in the same call. Each version must be the current or the upcoming version of its type. If the user already holds that version or a higher one, accounts records nothing and the call succeeds. Otherwise the user's email address must be verified, as [Verified email address](#verified-email-address) describes.

REST has the same two operations:

| Route | Request body | Response body |
|---|---|---|
| `GET /api/users/me/policies` | None | `{"acceptances": [...], "pending": [...], "upcoming": [...]}` |
| `POST /api/users/me/policies/accept` | `{"policies": [{"type": "tos", "version": "2.0.0"}]}` | The same body as the `GET` route, after the acceptance |

The REST items have the same fields as the GraphQL types. REST omits `url` when the policy has none.

In Go, `FindPolicies` on the `UserRepo` of `gqlclient` reads the three lists. `FindMe` does not read them, so call `FindPolicies` where you need the policy state. `gqlclient` has no method to accept a policy, because a backend must not send the acceptance.

These rules apply:

- **Send the user's own token.** A user accepts only for themselves, so the call must carry the token of the signed-in user. Accounts refuses `acceptPolicies` and both REST routes for every client token with `403`, including a client token that acts for a user. A client token that acts for a user can still read the three `Me` fields through the `me` query.
- **Send the acceptance from the user's browser.** Call `acceptPolicies` or the REST accept route from the page where the user accepts, with the user's token. The page's origin must be in `REEARTH_ACCOUNTS_ORIGINS`, or the browser blocks the call.
- **Do not send the acceptance from a backend.** The record is the evidence that this user accepted. With each acceptance, accounts stores the `Origin` header and the `User-Agent` header of the request that reaches it. If a backend sends the request, the record describes the backend and not the user. Accounts does not detect this, because the backend uses the user's own token.
- **Expect empty lists when the feature is off.** A deployment without the policy webhook secret has no policies. The three lists are then empty. `acceptPolicies` fails with `policies not configured`, and the REST accept route answers `404`.
- **Send the user to Dashboard for a pending policy.** Accounts never refuses a request because a policy is pending. When `pendingPolicies` is not empty, send the user to Dashboard's consent screen (ADR-0004 decision 8).

### Verified email address

Accounts records an acceptance only for a user whose email address is verified. One of these must be true:

- Accounts has marked the address verified, for example because the user opened the link in the verification mail.
- The user signed in through a login provider that gives the same address, ignoring case, and does not send `email_verified: false`. Accounts reads the token first. When the token lacks `email` or `email_verified`, accounts asks the `userinfo` endpoint that the issuer publishes, with the user's token. A password that accounts keeps itself does not count as a login provider.

Request the scopes `openid email profile` for the token. Without `email`, the provider gives no address, and the answer is `email_mismatch`.

If the token does not carry both `email` and `email_verified`, the issuer's `userinfo` endpoint must accept the token that you send to accounts. An issuer can refuse a token without `openid`, or a token whose audience is accounts. A new sign-in then gives `sign_in_again` again. Add the missing scope, or set up the issuer to put both claims in the token.

When accounts refuses, it records nothing and the policies stay pending. REST sends the text below as `message`. GraphQL sends it as the error message, with the code in `extensions.code`.

| REST status | Message | GraphQL code | What to do |
|---|---|---|---|
| `403` | `email_not_verified` | `EMAIL_NOT_VERIFIED` | Ask the user to verify the address. Then refresh the token and try again. |
| `403` | `email_mismatch` | `EMAIL_MISMATCH` | The provider gives another address, or none. Verifying does not help. Ask the user to sign in with the matching login or to contact support. |
| `401` | `sign_in_again` | `SIGN_IN_AGAIN` | The issuer refused the token, or the token cannot be used for this check. Ask the user to sign in again. If the answer stays the same, the scopes or the issuer's setup are the cause, as described above. |
| `429` | `too many email checks; retry later` | `RATE_LIMITED` | Accounts limits how often one user's calls reach the issuer. Wait a minute. See [Rate limits](#rate-limits). |
| `500` | `internal server error` in REST, `internal` in GraphQL | `INTERNAL` | The issuer failed, gave an answer that accounts cannot trust, or did not answer in 3 seconds. Try again. |

## Move an existing caller

The ADR-0002 changes break callers in three places.

**Service caller registry.** An entry with `integration_id` stops accounts at startup. The new entry has `name` and `act_as` instead. Change a caller in this order:

1. Make the caller send `X-Reearth-Act-As: integration:<integration ID>` on every call. An accounts release from before this change ignores the header.
2. Change the registry entry to `{"issuer": "https://idp.example.com/", "client_id": "abc123", "name": "example-app", "act_as": ["integration"]}`, with your own issuer, client ID, and name.

If you swap the order, the caller's calls become anonymous and get `403` until the header ships.

**Client gate.** Every route and field is closed to client tokens unless it is listed in [What a client token can reach](#what-a-client-token-can-reach). A call that worked before with a client token can now get `403`. Move each such call to the right credential: forward the user's token if a user started it, or ask for the route to be opened.

**Token issuers.** Accounts refuses to start when an issuer, or a `JWKSURI` in `REEARTH_AUTH`, is not an `https` URL on a DNS name. A local stack that uses an `http` issuer, or `REEARTH_MOCK_AUTH` with a placeholder `http://localhost` issuer, needs `REEARTH_ACCOUNTS_LOCAL_ISSUER=true`. With `REEARTH_MOCK_AUTH` on, accounts refuses every call that carries `X-Reearth-Act-As`.

The static keys `REEARTH_ACCOUNTS_REST_API_KEY` and `REEARTH_ACCOUNTS_SYNC_SSO_API_KEY` still work for their routes. ADR-0002 removes them one release after it ships. A client token cannot reach those routes, so plan the move with a user token or an opened route.

## Reference

### What a client token can reach

This table does not limit a user token. For a user token, the user's roles decide. A client token reaches only the routes and fields below, and only for the subject kinds marked. Every route or field not listed answers `403` to every client token, including routes added later.

<!-- client-surface:begin -->
| Route or field | No header | `integration:<id>` | `user:<id>` |
|---|---|---|---|
| REST `DELETE /api/integrations/self/workspaces` |  | yes |  |
| REST `DELETE /api/workspaces/:id` |  | yes |  |
| REST `DELETE /api/workspaces/:id/integrations` |  | yes |  |
| REST `DELETE /api/workspaces/:id/integrations/:integration_id` |  | yes |  |
| REST `DELETE /api/workspaces/:id/members` |  | yes |  |
| REST `DELETE /api/workspaces/:id/members/:user_id` |  | yes |  |
| REST `GET /api/auth/config` | yes | yes |  |
| REST `GET /api/integrations/self/workspaces` |  | yes |  |
| REST `GET /api/users/me` |  |  | yes |
| REST `GET /api/workspaces` |  | yes | yes |
| REST `GET /api/workspaces/:id` |  | yes |  |
| REST `PATCH /api/service/workspaces/:id/members/:user_id` |  | yes |  |
| REST `PATCH /api/workspaces/:id` |  | yes |  |
| REST `PATCH /api/workspaces/:id/integrations/:integration_id` |  | yes |  |
| REST `PATCH /api/workspaces/:id/members/:user_id` |  | yes |  |
| REST `POST /api/permissions/check` |  |  | yes |
| REST `POST /api/workspaces/:id/deactivate` |  | yes |  |
| REST `POST /api/workspaces/:id/restore` |  | yes |  |
| GraphQL query `actingIntegration` |  | yes |  |
| GraphQL query `authConfig` | yes | yes |  |
| GraphQL query `checkPermission` |  |  | yes |
| GraphQL query `findByAlias` | yes | yes |  |
| GraphQL query `findByID` | yes | yes |  |
| GraphQL query `findByIDs` | yes | yes |  |
| GraphQL query `findByName` |  | yes |  |
| GraphQL query `findByUser` |  | yes | yes |
| GraphQL query `findByUserWithPagination` |  | yes | yes |
| GraphQL query `findUsersByIDsWithPagination` | yes |  |  |
| GraphQL query `me` |  |  | yes |
| GraphQL query `node` |  | yes |  |
| GraphQL query `nodes` |  | yes |  |
| GraphQL query `publicUsers` | yes |  |  |
| GraphQL query `publicWorkspace` | yes | yes |  |
| GraphQL mutation `deleteWorkspace` |  | yes |  |
| GraphQL mutation `leaveAllWorkspaces` |  | yes |  |
| GraphQL mutation `removeIntegrationFromWorkspace` |  | yes |  |
| GraphQL mutation `removeUserFromWorkspace` |  | yes |  |
| GraphQL mutation `updateIntegrationOfWorkspace` |  | yes |  |
| GraphQL mutation `updateUserOfWorkspace` |  | yes |  |
| GraphQL mutation `updateWorkspace` |  | yes |  |
<!-- client-surface:end -->

The table is generated from `clientRoutes` in `server/internal/adapter/http/client_routes.go` and the `@client` and `@public` directives in `server/schemas`. To regenerate it, run `cd server && go test ./internal/app -run TestClientSurface -update`.

Inside an open route, accounts still checks the subject's role in each workspace, as it does for a user.

The GraphQL gate checks every root field of the operation before any resolver runs, including fields inside fragments, behind aliases, and under `@skip` or `@include`. If one field is closed, the whole operation gets `403`. `__typename` is allowed, except at the top level of an anonymous operation (see [Call without the header](#call-without-the-header)). Introspection is closed to client tokens.

### Errors

| Status | Body | Meaning |
|---|---|---|
| `401` | `{"message":"JWT is invalid."}` | The token failed validation: unknown issuer, bad signature, wrong audience, or expired. |
| `401` | REST: `{"status":401,"message":"Unauthorized","description":"Unauthorized"}`. GraphQL: plain text `Unauthorized`. | A valid token that accounts refuses as a client call: an unregistered client, client claims that do not fit, a subject kind not in `act_as`, an empty, repeated, or malformed `X-Reearth-Act-As`, `user:<id>` for a missing or deactivated user, `X-Reearth-Act-As` with a user token, or `X-Reearth-Act-As` while `REEARTH_MOCK_AUTH` is on. On GraphQL, also a request with no token, or with a user token whose `sub` has no account, for an operation that is not public. |
| `401` | `{"status":401,"message":"unauthorized","description":"authentication is required"}` | REST only. The route needs a user or an operator, and the request has neither. For example, no token, or a user token whose `sub` has no account. |
| `403` | `{"status":403,"message":"forbidden","description":"forbidden: this route is not open to client tokens"}` | REST only. The route is not open to your subject kind. |
| `403` | `{"errors":[{"message":"this operation is not open to client tokens","extensions":{"code":"FORBIDDEN"}}],"data":null}` | GraphQL only. A root field of the operation is not open to your subject kind. |
| `400` | An error with the code `TOO_MANY_MAIL_REQUESTS`. | GraphQL only. One operation asks for more than one of `createVerification` and `startPasswordReset`. See [Rate limits](#rate-limits). |
| `429` | REST: `{"status":429,"message":"too many user lookups; retry later",...}`, or the message `too many verification or password-reset requests; retry later` or `too many email checks; retry later`. GraphQL: an error with the code `RATE_LIMITED`. For the email checks, GraphQL answers with HTTP `200`. | Too many user lookups, on a deployment that enforces the limit, too many verification or password-reset requests from one IP address, or too many email checks for one user. See [Rate limits](#rate-limits). |
| `500` | `{"message":"Something went wrong while checking the JWT."}` | The `Authorization` header is not `Bearer <token>`. |

Accounts gives the same `401` for every client refusal, so the response does not say which check failed. The accounts log records a reason code with your client ID. Ask the operator for it.

Other GraphQL errors, such as a permission error inside a resolver, come back with HTTP `200` and an `errors` array.

Decide on the HTTP status and `extensions.code`, not the error text. The one exception is the REST accept route: its two `403` answers differ only in `message`, so read `email_not_verified` and `email_mismatch` there. Those texts do not change.

### Rate limits

Accounts limits user lookups. Each user-lookup field in a GraphQL operation costs one token, so an alias repeated ten times costs ten. The lookup fields are `node`, `nodes`, `user`, `searchUser`, `findUserByAlias`, `findUsersByIDs`, `findUsersByIDsWithPagination`, `publicUsers`, `userByNameOrAlias`, `userByNameOrEmail`, and the workspace reads that return members: `findByID`, `findByIDs`, `findByName`, `findByAlias`, and `publicWorkspace`. Each REST user-lookup request, and each `GET /api/workspaces` or `GET /api/workspaces/:id`, costs one token. The REST user-lookup routes are closed to client tokens.

All calls with one client token share one bucket, keyed by the issuer and the client ID, whatever subject they act for and whatever IP address they come from. A user token has its own bucket. A request with no token is bucketed by IP address.

By default the limit only logs. Accounts writes a warning for each lookup over the budget, and no call gets `429`. A deployment that turns enforcement on refuses those lookups with `429`. The default budget refills at 120 lookups a minute with a burst of 60, on each accounts instance, and the deployment can change both numbers. The response has no `Retry-After` header. On a `429`, back off and retry.

Accounts also limits requests for a verification or password-reset mail (`createVerification` and `startPasswordReset`, and the REST routes `POST /api/users/verifications` and `POST /api/users/password-reset/start`). They share one bucket for each IP address, with or without a token. This limit refuses by default with `429`: the budget refills at 10 requests a minute with a burst of 5, on each accounts instance, and the deployment can change both numbers. Both limits count an IPv6 address by its /64 prefix, so addresses in one /64 share a bucket. A deployment on a managed platform (Cloud Run or Kubernetes) that lists no trusted proxies only logs requests over this budget, as the user-lookup limit does by default, until it sets them. A GraphQL operation can ask for only one of the two mutations. Accounts refuses an operation with more with `400` and the code `TOO_MANY_MAIL_REQUESTS`, and runs none of them.

A verification mail also has a wait for each user. After the provider accepts a mail, `createVerification` sends no other for 24 hours. If the provider refuses the mail or takes too long, the next `createVerification` can send one after 5 minutes. A mail that took too long can still arrive, so a user can get two. The answer is the same in every case, so tell the user that an earlier mail can still be valid.

When a user accepts a policy, accounts limits the email checks that reach the user's issuer: 6 a minute with a burst of 5 for each user, on each accounts instance. This limit always refuses, and the deployment cannot change it. A check that the stored mark or the token decides does not count.

GraphQL operations also have a complexity limit and a depth limit, 6000 and 10 by default.

### Logs

Accounts logs every client call with your client ID (`caller_client_id`), your registered name (`caller_name`), and the subject (`acting_for`: `integration:<id>`, `user:<id>`, or `none`). It never logs the token, the raw header, or an email address.
