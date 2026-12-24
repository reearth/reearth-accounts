# Turning on policy acceptance and account mail

Use this runbook to turn on policy acceptance and to send account mail from reearth-accounts. It covers ADR-0004 decisions 1, 2, 10, 11 and 13. The runbook follows the code, so read it as the source of truth where the ADR differs.

Both features are off by default. A deployment with none of the settings below behaves as it did before.

## What you are turning on

- **Policy acceptance.** A system of your choice, the sender, posts your policy versions to accounts in a signed webhook. ADR-0004 decisions 1 to 3 describe the payload. Accounts keeps each version and records which users accepted it. Products read `pendingPolicies` and ask the user.
- **Account mail.** Accounts sends verification and password reset mail through a provider you choose. Queued mail goes through an outbox that a maintenance pass sends.

You can turn on mail without policies, and policies without mail.

## Settings

Accounts reads all of these from the environment. A bad value stops startup with an error that names the variable.

### Policy acceptance

| Variable | Default | Meaning |
|---|---|---|
| `REEARTH_ACCOUNTS_POLICY_WEBHOOK_SECRET` | empty | The shared secret for the policy webhook. Setting it turns the feature on. |
| `REEARTH_ACCOUNTS_TRUSTED_PROXIES` | empty | Comma-separated IPs or CIDRs of the proxies in front of accounts. |

Without the secret, `POST /api/policies/webhook` returns `404`, and `GET /api/users/me/policies` returns empty lists.

Set `REEARTH_ACCOUNTS_TRUSTED_PROXIES` to the proxies' own addresses, the load balancer's included. Accounts uses the client IP for some rate limits, and does not store it with an acceptance. Accounts reads `X-Forwarded-For` only from a listed proxy, so an unlisted proxy shows every user as the proxy's address. A listed address can set the client IP that accounts uses, so never list a whole private range. A prefix that covers every address, such as `0.0.0.0/0`, fails startup. An empty value uses the connection address.

### Mail provider

| Variable | Default | Meaning |
|---|---|---|
| `REEARTH_ACCOUNTS_MAILER` | empty | The provider, `sendgrid`, `ses` or `cloudflare`. Any other value fails startup. |
| `REEARTH_ACCOUNTS_MAILER_FROM_EMAIL` | empty | The sender address. Required for every provider. |
| `REEARTH_ACCOUNTS_MAILER_FROM_NAME` | empty | The sender name. Optional. |
| `REEARTH_ACCOUNTS_SENDGRID_API_KEY` | empty | Required for `sendgrid`. |
| `REEARTH_ACCOUNTS_CLOUDFLARE_ACCOUNT_ID` | empty | Required for `cloudflare`. |
| `REEARTH_ACCOUNTS_CLOUDFLARE_API_TOKEN` | empty | Required for `cloudflare`. |

`ses` has no settings of its own. It uses the AWS credentials of the runtime, so give the runtime permission to send from the `FROM_EMAIL` identity.

Startup fails when a field that the chosen provider needs is empty. Accounts trims surrounding spaces from the address, the key, the account ID and the token before it checks them.

The `smtp` provider in the ADR is not available. Accounts does not read any SMTP variable.

With no provider set, accounts does not send mail. It drops each synchronous mail and logs a warning with the mail kind and the user ID, never the address or body. When `REEARTH_DEV=true`, it prints the mail text to stdout instead, which is for a developer machine only. Queued mail waits, and ends `failed` once it is older than the outbox TTL.

### Maintenance pass

A pass sends queued mail, retries failures and deletes expired records.

| Variable | Default | Meaning |
|---|---|---|
| `REEARTH_ACCOUNTS_MAINTENANCE_INTERVAL` | `30s` | How often each instance runs a pass. `0` turns the loop off. A negative value fails startup. |
| `REEARTH_ACCOUNTS_MAINTENANCE_KEY` | empty | The key for `POST /api/maintenance/run`. At least 32 bytes, with no leading or trailing space. |
| `REEARTH_ACCOUNTS_MAILER_RATE` | `2` | The most messages a pass sends per second. Must be above `0`. |
| `REEARTH_ACCOUNTS_MAILER_MAX_ATTEMPTS` | `5` | Attempts before a record ends `failed`. Must be at least `1`. |
| `REEARTH_ACCOUNTS_MAILER_OUTBOX_TTL` | `720h` | How long a record may stay `pending`, and how long finished records are kept. Must be above `0`. |

Set the rate to the provider's per-second limit divided by the number of passes that can run at once. Each running instance can run one pass, and the scheduled route adds another.

`REEARTH_DEV` is a boolean. Leave it unset or `false` in any deployed environment.

## Where a pass runs

Pick one of two ways.

**Default.** Leave the interval at `30s`. Each instance runs its own pass. This works where an instance has CPU between requests.

**Scheduled.** Use this where an instance gets CPU only while it serves a request. A background pass there can stop between claim and send and leave the record in the `unknown` state, which is never resent.

1. Set `REEARTH_ACCOUNTS_MAINTENANCE_INTERVAL=0`.
2. Set `REEARTH_ACCOUNTS_MAINTENANCE_KEY` to a random value of at least 32 bytes. Keep it in your secret store.
3. Have a scheduler send `POST /api/maintenance/run` with the header `X-Accounts-Maintenance-Key` set to that value. A minute apart is a sensible start.

Each call runs one pass for up to 30 seconds and returns the counts. A wrong or missing key returns `401`. With no key set, the route returns `404`.

With neither a loop nor a scheduled call, accounts sends no queued mail and deletes no expired records.

## Turn on policy acceptance

Follow the order. The webhook route answers `404` until accounts has the secret.

1. **Decide about existing users.** Turning the feature on makes every existing user pending for each required policy type. Accounts has no tool to backfill acceptances. If existing users should count as accepted, write their acceptance records before you continue. Otherwise each user accepts once on their next visit to a product that reads `pendingPolicies`.
2. **Set the secret in accounts.** Set `REEARTH_ACCOUNTS_POLICY_WEBHOOK_SECRET` to a long random value. Set `REEARTH_ACCOUNTS_TRUSTED_PROXIES` as described above. Deploy.
3. **Set up the sender.** Give it the same secret and the URL `<accounts base URL>/api/policies/webhook`.
4. **Load the versions.** Have the sender post the version in force of each type, with the current time as `timestamp`. If a type also has an upcoming version, post that next, with a later `timestamp`. Never post an old list with a new `timestamp`, because accounts takes it as the newest.
5. **Check it works.** See the next section.

Accounts keeps every version it receives. A version whose `effectiveDate` is still in the future is upcoming, and a type has no current version until one takes effect. Nothing is pending for a type that has no current version.

To publish a new version later, have the sender post it. No accounts deploy is needed. Accounts cannot notice a failed delivery, so check the response in the sender. After a `5xx` or no answer, send the same request again. If a `200` lists a type under `ignored` that you did not send before, post your current versions with a new `timestamp`.

## Check it works

1. Get a user token for a test user, as [Calling the accounts API](../api-clients.md) describes.
2. Call `GET /api/users/me/policies` with the header `Authorization: Bearer <token>`.
3. Read the result.
   - A `200` with empty lists means no required version is in effect yet, or the user has accepted everything.
   - A required type whose current version the user has not accepted appears under the pending list.
   - If you expected a pending policy, check the sender's last response first. The version may not have arrived, may not be in effect yet, or may not be `required`.

Also look at the response that the sender got. `200` lists the policy types that accounts applied and those it ignored. `401` means the signature is missing or malformed, or the secrets differ. `404` means accounts has no secret. `400` means the payload has a missing or malformed field, or a `timestamp` more than five minutes ahead. `413` means the body is over 1 MiB.

To check mail, trigger a verification mail for a test user and confirm it arrives. If it does not, look in the accounts log for `mail send failed`. For queued mail, confirm that a pass is running, by the loop or by the scheduled call.

## Turn it off

- **Policies.** Remove `REEARTH_ACCOUNTS_POLICY_WEBHOOK_SECRET` and deploy. The webhook returns `404`, `pendingPolicies` returns `[]`, and accounts stops asking users. Saved versions and acceptances stay in the database, so turning it back on resumes from them. Also stop the sender, because its requests now get `404`.
- **Mail.** Remove `REEARTH_ACCOUNTS_MAILER` and deploy. Accounts drops synchronous mail. Queued mail stays `pending` until it ends `failed` at the TTL.
- **Maintenance.** Remove `REEARTH_ACCOUNTS_MAINTENANCE_KEY` to make the route return `404`, and stop the scheduler. Set the interval to `0` to stop each instance's loop.

## Where the ADR and the code differ

- The ADR lists `smtp` as a provider with `REEARTH_ACCOUNTS_SMTP_*` settings. The code offers only `sendgrid`, `ses` and `cloudflare`.
- The ADR describes staff-started policy notices. This repository has no route for them, so a notice cannot be sent from here.
