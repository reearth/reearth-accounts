# ADR-0004: Policy acceptance and account mail

- **Status:** Accepted 2026-12-24
- **Date:** 2026-11-14
- **Deciders:** @pyshx

## Context

This section describes accounts and Dashboard as they were on 2026-11-14, before this ADR was implemented.

An operator of Re:Earth services needs users to accept its terms of service and privacy policy. It needs to know who accepted which version, and it needs to ask again when a policy changes in a way that requires consent. Several products share one user account, so an acceptance recorded in one product counts in all of them.

Accounts owns the user record, and every product calls it at sign-in, so accounts keeps the acceptances. Constraints:

1. Accounts is open source. A deployment without policies, including a self-hosted one, sees no change. No operator's policy names, versions or text belong in the code.
2. Policies change on the operator's schedule, not on accounts releases. A policy update needs no deploy.
3. Not every change needs new consent. Accounts requires versions in the form `X.Y.Z` and gives each part a meaning. A patch fixes wording and is only posted. A minor change adds items or definitions, and users get an email notice. Continued use counts as consent. A major change also needs explicit acceptance at login.
4. Notice comes before the change. The operator publishes a new version ahead of its effective date, and its staff decide when to send the email notice. The lead time depends on the bump level and is the operator's policy.
5. An acceptance record is evidence. It is tied to an exact version, no other caller can forge it, and it holds personal data, so ADR-0003 applies.
6. Accounts provides data, not screens. The screens belong to the products.

Dashboard already asks for consent, but it records the answer in the browser. Its consent modal links both texts, and declining signs the user out. Accepting writes the user ID and the accepted versions to `localStorage`. Dashboard compares that record with version constants compiled into its own code, and it keeps its own copy of the policy texts. Such a record is not evidence:

- No server holds it, and the user can edit it.
- Another browser or device asks again, and other products never see it.
- It asks again on any version change, a patch included, and a new version needs a Dashboard deploy.

Dashboard also has a notice bar that staff manage from its admin console, which announces an upcoming change on the site.

Policy notices need email, and accounts cannot send any today. `internal/app/repo.go` builds the reearthx mailer from an empty `mailer.Config`, so every deployment gets the reearthx `logger` mailer. That mailer prints the plain-text body to stdout. Signup verification, password reset and the CIP verification resend all go through it, so their links reach the logs and never reach the user. The reearthx mailer has more limits:

- `smtp` and `ses` send one message with every recipient in the `To` header, so recipients see each other's addresses.
- `sendgrid` sends one message per recipient and returns on the first error, so the caller cannot tell which recipients got the message.
- No provider separates a transient error from a permanent one, and none retries.
- `ses` returns a nil `Mailer` when its AWS configuration fails to load.
- `mailer.New` falls back to `logger` for any provider name it does not know, so a misspelled name prints mail bodies.
- Every send logs the recipient's name, address and subject at info level.
- `smtp` builds a message that is not valid MIME. Its headers and body are not separated, it has no top-level MIME headers, and it does not encode a non-ASCII subject.

#364 tried to add a Cloudflare Email Service mailer as a separate package in accounts, with its own `Mailer` interface. Review found that it reported success without reading the response, so a bounce returned no error. It also had no HTTP timeout, and it was never wired in. The PR was closed. The provider choice still stands, but a provider belongs in the shared mailer, not in accounts.

The storage and runtime shape the rest:

- On MongoDB, accounts gets transactions only from a replica set, and it saves a user or a workspace as a whole document. Two writes that must agree can disagree after a crash, and two saves of one user can overwrite each other.
- The MongoDB `user` collection rejects unknown fields. Its schema changes only when someone runs the migration job.
- Nothing in accounts runs outside a request today. An instance may also get CPU only while it serves a request.
- The admin API is a separate binary with no mailer.

"Policy" also names workspace plan policies in accounts (`workspace.PolicyID`, `REEARTH_POLICY_DEFAULT`). This ADR means legal policies only.

## Decision

### Policies

1. **Policy versions arrive by a signed webhook, and the feature is off without its secret.** `REEARTH_ACCOUNTS_POLICY_WEBHOOK_SECRET` turns the feature on. With no secret, the webhook route returns `404`, `pendingPolicies` returns `[]`, `acceptPolicies` fails with `policies not configured`, and nothing else changes.

   Any system that holds the secret can be the sender. All senders share one secret, and each can change every type. A sender posts a JSON payload, and accounts reads three fields:
   - `event`, which must be `policy_version_updated`.
   - `timestamp`, the RFC 3339 time at which the sender built the payload.
   - `versions`, which maps each policy type to one version: the upcoming one, or the one in force when nothing is upcoming. A type that the payload leaves out does not change.

   Accounts ignores all other fields, and works out the kind of each change itself.

   ```json
   {
     "event": "policy_version_updated",
     "timestamp": "2026-11-20T03:00:00Z",
     "versions": {
       "tos": {
         "version": "2.0.0",
         "effectiveDate": "2027-01-01T00:00:00Z",
         "required": true,
         "title": { "en": "Terms of Service", "ja": "利用規約" },
         "url":   { "en": "https://…", "ja": "https://…" }
       }
     }
   }
   ```

   - A type key matches `^[a-z0-9_-]{1,64}$`. Accounts uses it in mail keys, so it cannot contain `:`.
   - `version` matches `^[0-9]+\.[0-9]+\.[0-9]+$`.
   - `effectiveDate` is an RFC 3339 date and time with an offset. A date alone is rejected. A time in the past puts a new version into effect at once, but it becomes the current version only if its `effectiveDate` is later than that of the version in force.
   - `required` is `true` or `false`.
   - `title` maps a language tag to the policy's name in that language. Use the base language, such as `en` or `ja`. Accounts looks for the user's exact tag, then its base language, then `en`, then the first key in alphabetical order. An empty name is not skipped, so give every key a name.
   - `url` is optional. It maps language tags to absolute `http` or `https` addresses of the published text, and accounts picks one in the same way. Accounts does not check the addresses, and never reads or serves policy text. Give a `required` policy a `url`, because without one the consent screen and the notice cannot link the text. The operator keeps the published text in step with its version.
   - A payload with a missing or malformed required field is rejected whole with `400`, and accounts saves nothing from it.

2. **Accounts accepts only a signed webhook.** The route is `POST /api/policies/webhook`. It takes no user or service token, so the signature is its only check. The sender sends no `Authorization` header.
   - The request must carry `X-Policy-Signature: sha256=<hex>`, the HMAC-SHA256 of the raw body keyed with the secret. Accounts reads at most 1 MiB, checks the signature over the exact bytes it received, and compares it in constant time. A missing or malformed signature, or a mismatch, gets `401`.
   - A `timestamp` more than five minutes in the future gets `400`.
   - A valid request gets `200` with `{"applied": [...], "ignored": [...]}`, which lists policy types. A type is ignored when accounts has already applied this payload or a newer one. `applied` means that the payload is now the newest for the type, not that a version already in effect changed. A body over 1 MiB gets `413`.
   - After a `404`, a `5xx` or no answer, the sender can repeat the request unchanged. Some types may already be applied, and a repeat never undoes a newer payload. After a `400`, `401` or `413`, the sender must correct the request first.
   - `timestamp` orders the deliveries (decision 3). Each new payload needs a later `timestamp` than the one before it, by at least one millisecond. When two different payloads have the same `timestamp`, the one with the higher version wins, so a withdrawal with the same `timestamp` can be ignored. Old versions sent with a new `timestamp` count as the newest, so the sender builds each payload from the operator's versions at that time.
   - The webhook lands on one instance. Every instance reads the per-type records of decision 3 and caches them for at most one minute. `acceptPolicies` reloads it once before it rejects a version, so a version delivered in the last minute can be accepted on any instance.

3. **Accounts keeps every version it receives, and each type has at most one upcoming version.** A payload holds one entry per type. Once the operator publishes a new version ahead of its `effectiveDate`, the payload no longer shows the version in force. Accounts therefore keeps one record per type in a `policy_types` collection. The record lists every version accounts has received for that type.
   - For each type, accounts keeps the `timestamp` of the newest payload it has applied, and ignores a payload with an older one, so a replayed request changes nothing. If the older payload holds a version that accounts has not seen, accounts keeps that version as withdrawn. Applying a payload to a type is one conditional write of that type's record. A stop therefore cannot leave a type with two upcoming versions or with none, and two instances applying two payloads in either order end in the same state.
   - A type that accounts has never seen is created only by a payload that is not older than the newest payload applied to any type. If such a type is listed in `ignored`, the sender builds a new payload from the operator's current versions, with a new `timestamp`.
   - After it writes the type's record, accounts copies each version to a `policy_versions` collection, keyed by type and version. This copy is an archive, and accounts never reads it to decide anything. A stop before the copy leaves only the archive behind. The next payload for the type, a resend included, completes it.
   - The payload's entry for a type decides that type's upcoming version. If the entry is a version not yet in effect, it becomes the upcoming version, and any other version of the type not yet in effect is withdrawn. If the entry is a version already in effect, any version of the type not yet in effect is withdrawn. To withdraw a version published by mistake, the sender sends the full entry of the version in force again, with a new `timestamp`. If no version is in force yet, the sender can only replace the upcoming version with another one.
   - Leaving a type out of the payload withdraws nothing. To stop asking for a type, the operator publishes a new version with `required: false`.
   - A version stops changing one minute before its `effectiveDate`. A correction or withdrawal that arrives later has no effect on it, although the response lists the type as `applied`. After that, a correction needs a new version.
   - A later payload can correct the `effectiveDate`, `required`, `title` or `url` of a version that has not taken effect. A correction must not change the policy text: acceptances of that version keep counting, and accounts stores no copy of the text. To change the text, the operator publishes a new version, which withdraws the old one and its acceptances.
   - Accounts keeps a withdrawn version marked as withdrawn. While it is withdrawn, it does not take effect, and an acceptance of it counts for nothing. A newer payload that names the version again publishes it again, and its earlier acceptances count again.
   - Accounts never changes a version that has taken effect, and never deletes a version.
   - The **current** version of a type is the saved version, not withdrawn, with the latest `effectiveDate` that has passed.
   - The **upcoming** version is the saved version, not withdrawn, whose `effectiveDate` has not passed.
   - Before any version of a type takes effect, the type has no current version and nothing is pending.

4. **Only a major version asks for consent.** A policy is pending for a user when all of these hold:
   1. The current version is `required`.
   2. Among the versions of that type that are not withdrawn, the user has accepted none, or only versions with a lower major number than the current one.

   A minor or patch change is never pending.

5. **Each acceptance is one record, and that record is both the evidence and the consent state.** Accounts appends each acceptance to `policy_acceptances`, unique on user, type and version. A record holds the user ID, type, version, time of acceptance and calling client. The calling client is the request's `Origin` and `User-Agent` headers. A record does not hold the client's IP address.
   - The user's browser calls `acceptPolicies` on accounts directly, with the user's own token. The record then holds the `Origin` and `User-Agent` of the user's own browser. A product server does not accept on the user's behalf, because the record would describe that server. Accounts cannot detect a server that forwards the user's token, so this is a rule for products.
   - A user's acceptance of a type is the highest version among their records that is not withdrawn. `Me.policyAcceptances` returns `{type, version, acceptedAt}` per type at `@visibility(level: SELF)` (ADR-0003 decision 4).
   - The user document does not change. A field there would be a second copy that can disagree with the records, and a whole-document save of the user could erase it.
   - No API returns the calling client.
   - Accounts deletes a user's records when it deletes the user. While the user exists, it keeps at least the newest record per type in `policy_acceptances`, because that record is the acceptance. How long older records are kept is an open question.

6. **A user accepts only the current or upcoming version, only for themselves, and only with a verified email address.**
   - GraphQL: `Me.pendingPolicies: [PolicyVersion!]!`, `Me.upcomingPolicies: [PolicyVersion!]!`, `Me.policyAcceptances`, and `acceptPolicies(input: [{type, version}]): AcceptPoliciesPayload` with a `me` field. A `PolicyVersion` carries its type, title, version, `effectiveDate` and `url`, so a product can show a notice before the change.
   - REST (ADR-0001): `GET /api/users/me/policies` returns acceptances, pending policies and upcoming policies. `POST /api/users/me/policies/accept` takes the same input as the mutation.
   - `acceptPolicies` rejects an unknown type, and any version that is neither current nor upcoming, so a stale page cannot record consent to old text.
   - `acceptPolicies` records nothing for a user whose email address is not verified, because nobody has shown that they own it. REST answers `403` with the message `email_not_verified`, and GraphQL returns the same message as an error. The policies stay pending, and the user can accept after verification.
   - Accounts trusts the login provider. An address counts as verified when accounts has marked it verified, or when the user signed in through a provider that gives the same address, ignoring case, and does not say `email_verified: false`. Many users created through a provider are never marked verified in accounts, and this rule covers them. For a password that accounts keeps itself, only its own mark counts.
   - Accounts reads what the provider says from the user's token, and asks the issuer's `userinfo` endpoint when the token lacks the address or `email_verified`. When the provider gives a different address or none, the message is `email_mismatch`, because verifying again would not help.
   - Accounts checks only when an acceptance would be recorded, and does not store the result. If the issuer cannot be reached or fails, `acceptPolicies` fails with a server error and records nothing. If the issuer refuses the token, `acceptPolicies` answers `401` and the user must sign in again. An issuer without a `userinfo` endpoint is not a failure: the token decides alone.
   - Accepting a version the user already holds, or a lower one, does nothing and writes no record.
   - Accepting the upcoming version also counts for the current one, because pending compares major numbers.
   - A service caller (ADR-0002) cannot accept for a user. A client acting for a user can read that user's policy state through the `me` query in GraphQL, but not through REST, where both policy routes return `403` to every client token.

7. **Signup records no acceptance.** `signup` and `signupOIDC` take no policy list. A new user's policies are pending, and the user accepts at first sign-in through `acceptPolicies`, after their email address is verified (decision 6). There is one way to accept, and no acceptance has to wait for a verification that may never come.

8. **Accounts does not block requests.** Accounts never refuses its own routes because a policy is pending, since the acceptance flow needs them. Products read `pendingPolicies` when they load the signed-in user and act on it.
   - Dashboard hosts the one consent screen. Another product sends a user with a pending policy there, and Dashboard sends the user back after they accept. One screen gives one path for the evidence.
   - For a user whose email address is not verified, the consent screen asks them to verify it first (decision 6).
   - The product passes its own name to Dashboard, not a return URL. Dashboard maps the name to an address in its configuration and ignores a name it does not know. A link to the consent screen therefore cannot redirect a user to an address that someone else chose.
   - When a product cannot reach accounts to read `pendingPolicies`, it lets the user in and logs the failure. It checks again the next time it loads the user.
   - A product with no Dashboard address configured does not redirect, and nothing changes for its users.

   A major change moves through accounts like this:

   ```mermaid
   sequenceDiagram
       actor Staff as Operator staff
       participant Sender as Policy sender
       participant Adm as Admin API
       participant Acc as Accounts
       participant P as Product
       participant D as Dashboard
       actor U as User
       Staff->>Sender: Publish tos 2.0.0 with a future effectiveDate
       Sender->>Acc: Signed webhook with tos 2.0.0
       Acc->>Acc: Save tos 2.0.0 as upcoming
       Staff->>Adm: POST /api/v1/policies/tos/notices
       Adm->>Adm: Record the notice in policy_notices
       Acc->>Acc: Queue one mail_outbox record per user
       Acc-->>U: Notice email
       Note over Acc: effectiveDate passes, tos 2.0.0 becomes current
       U->>P: Sign in
       P->>Acc: Me.pendingPolicies
       Acc-->>P: tos 2.0.0
       P->>U: Redirect to Dashboard with the product's name
       U->>D: Open the consent screen
       D->>U: Link the text and ask for acceptance
       U->>Acc: Accept: the browser calls acceptPolicies([{tos, 2.0.0}])
       Acc->>Acc: Append to policy_acceptances
       D->>U: Redirect to the product's configured address
   ```

9. **Staff start policy notices, and accounts sends each one once per user and version.** Accounts sends no notice on its own when a webhook delivers a new version. A staff member starts one through the admin API, after the new version has arrived with a future `effectiveDate`.
   - `POST /api/v1/policies/:type/notices` records a notice for the upcoming version of that type in `policy_notices`. It needs the admin permission `policy:notify`. The admin API only records the notice. The accounts server queues and sends the mail (decision 13), so the admin API needs no mail settings.
   - The request fails when the type has no upcoming version, when the type is not `required`, or when the upcoming version is a patch over the current one.
   - The request names an audience. `all` reaches every active user with an email address. It does not require a verified address, because many users created through an identity provider are never marked verified. `owners` reaches only owners of a non-personal workspace, for terms that address notices to the customer organization rather than to each user. A major notice skips users who have already accepted the upcoming version.
   - Accounts pages through the audience and queues one record per user with the key `policy:<type>:<version>:<user>`, so a repeated request queues nothing new. Accounts also keeps the notice in `policy_notices` after it has paged the audience and does not page it again, so a repeated request sends nothing after the outbox records are deleted. The exception is a version that was withdrawn and then published again. Its notice starts over, and a user whose earlier outbox record has been deleted gets the mail a second time.
   - Accounts builds the mail when it sends it. It names the policy, its new version and its `effectiveDate`, and links to its `url` in the user's language. A queued notice is not sent when its version is no longer the upcoming one, or when the user has accepted it in the meantime.
   - `GET /api/v1/policies/:type/notices` needs `policy:read`. It returns each notice for the upcoming version and the number of its records in each outbox state. While accounts has no mail provider, nothing is sent, and the counts show it.
   - This decision can ship after decisions 1 to 8.

### Mail

10. **Accounts uses the reearthx mailer and fills its config from the environment.** Accounts keeps calling `mailer.New`, but passes a `mailer.Config` built from its settings instead of an empty one. It adds no provider of its own. `REEARTH_ACCOUNTS_MAILER` sets `mailer.Config.Mailer` to `sendgrid`, `smtp`, `ses` or `cloudflare`. Accounts checks the name against the providers that its reearthx version has, and any other value fails startup, so a misspelled name cannot fall back to `logger`. Until reearthx has `cloudflare`, that name fails startup too. The other fields map to the matching provider config:
    - `REEARTH_ACCOUNTS_MAILER_FROM_EMAIL`, for every provider.
    - `REEARTH_ACCOUNTS_MAILER_FROM_NAME`, for `sendgrid`, `ses` and `cloudflare`. The reearthx `smtp` config has no sender name.
    - `REEARTH_ACCOUNTS_SENDGRID_API_KEY`, for `sendgrid`.
    - `REEARTH_ACCOUNTS_SMTP_HOST`, `_PORT`, `_USERNAME` and `_PASSWORD`, for `smtp`. A provider that offers SMTP submission, such as Resend, uses `smtp`. Accounts offers `smtp` only after reearthx builds valid MIME (Consequences).
    - None for `ses`, which uses the runtime's AWS credentials.
    - `REEARTH_ACCOUNTS_CLOUDFLARE_ACCOUNT_ID` and `REEARTH_ACCOUNTS_CLOUDFLARE_API_TOKEN`, for `cloudflare`. reearthx gets this provider first (Consequences). It calls the Cloudflare Email Service REST API. It reads the response and returns an error for any failure the API reports, and it sets an HTTP timeout.

    Accounts does not offer the reearthx `direct` mailer, which its own source marks as not working. Startup fails when a selected provider is missing a field or fails to initialize.

    Accounts wraps the mailer in one accounts interface that takes a mail kind, the recipient's user ID when it is known, and one rendered message. Every send goes through it, the CIP verification resend included. Decisions 11 to 13 describe that interface. They do not replace the reearthx mailer.

11. **Without a provider, accounts drops mail instead of printing it.** When `REEARTH_ACCOUNTS_MAILER` is unset, a synchronous send logs a warning with the mail kind and the recipient's user ID when it is known, and returns success as it does today. It never logs the address, subject or body. Only when `REEARTH_DEV=true` does it print the body, for local development. Queued mail is not sent without a provider. It waits, and a record still `pending` after the outbox TTL ends `failed` (decision 13). Setting a provider later does not send mail older than that.

12. **Each message has one recipient.** Accounts calls `SendMail` with exactly one contact, so no recipient sees another's address and a failure belongs to one recipient.

13. **Bulk mail goes through an outbox, and short passes send it.** Policy notices (decision 9) and invitation emails (ADR-0005) are queued in a `mail_outbox` collection first. Verification, password reset and verification resend stay synchronous.
    - A record has a unique key chosen by the feature, a mail kind, the IDs the mail refers to, and a recipient. The recipient is a user ID, or an address only for a person without an account. It also has a state (`pending`, `sending`, `sent`, `failed`, `unknown`), an attempt count, the next attempt time and a claim. Queuing a key that exists does nothing.
    - Accounts reads the address, the language and the text when it sends. A user who changed their address gets mail at the new one. A record whose user, version or invitation is gone, or no longer applies, ends `failed` with a reason code.
    - A **pass** does all outbox work in a time budget. It expires old claims, queues records for new notices, claims a due `pending` record with one atomic update, sends it, and records the result only if its claim still holds. It retries a transient error (a network error, `429`, or a `5xx`) with exponential backoff, up to `REEARTH_ACCOUNTS_MAILER_MAX_ATTEMPTS` (default 5), and then marks the record `failed`. A permanent error marks it `failed` at once. A pass also marks `failed` any `pending` record older than `REEARTH_ACCOUNTS_MAILER_OUTBOX_TTL` (default `720h`), deletes `sent`, `failed` and `unknown` records older than that, and deletes ended invitations past their retention (ADR-0005 decision 11).
    - A claim lasts 10 minutes. A record whose claim expires while it is `sending` becomes `unknown` and is never resent. A send that returns an error is retried, so a recipient can get a message twice when the provider accepted it and the response was lost.
    - Three things start a pass. Each accounts instance runs one every `REEARTH_ACCOUNTS_MAINTENANCE_INTERVAL` (default `30s`, `0` turns it off). A scheduler can call `POST /api/maintenance/run` with the header `X-Accounts-Maintenance-Key` set to `REEARTH_ACCOUNTS_MAINTENANCE_KEY`. That route returns `404` when no key is set. The request that queues an invitation email also sends that record after it commits.
    - A deployment whose instances get CPU only while they serve a request sets the interval to `0` and calls the route on a schedule. Otherwise a pass could stop between claim and send and leave the record `unknown`.
    - A pass sends at most `REEARTH_ACCOUNTS_MAILER_RATE` messages per second (default 2). The operator sets it to the provider's limit divided by the number of passes that can run at once.
    - The admin API never sends mail and never runs a pass.
    - Accounts deletes all of a user's records when it deletes the user.

    ```mermaid
    stateDiagram-v2
        [*] --> pending: queued
        pending --> sending: a pass claims the record
        pending --> failed: older than the TTL
        sending --> sent: provider accepts
        sending --> pending: transient error, attempts left
        sending --> failed: permanent error, no attempts left, or nothing to send
        sending --> unknown: claim expires
        sent --> [*]: deleted after the TTL
        failed --> [*]: deleted after the TTL
        unknown --> [*]: deleted after the TTL
    ```

14. **Mail is rendered in the user's language.** Templates for every mail accounts sends (verification, password reset, verification resend, policy notice and invitation) are embedded in accounts, in English and Japanese. Accounts picks one by the user's `lang`, and uses English for any other or unset language. A test fails when a mail kind lacks a language.

## Consequences

- A deployment without the webhook secret sees no change except the removed signup input below. The new fields return empty values.
- `signup` and `signupOIDC` do not take `policies`, which v2.0.0 accepted (decision 7). A GraphQL call that sends it fails. REST ignores it.
- The operator sets the secret in accounts before the sender posts, because the webhook route answers `404` until then. If a version is in force and another is upcoming when the feature is turned on, the sender posts the version in force first, and then the upcoming one with a later `timestamp`. If accounts receives only the upcoming one, the type has no current version until that version takes effect.
- The operator turns the feature on, and checks that accounts has the versions, before it deploys the Dashboard release that reads `pendingPolicies`. In the other order, Dashboard stops asking for consent before accounts starts. The other products follow Dashboard, because they send users to its consent screen.
- Turning the feature on makes every existing user pending for each required type. An operator who wants existing users to count as accepted must backfill acceptances first.
- A policy update is one webhook delivery. No accounts deploy is needed. Notice timing stays with the operator's staff, who publish the version early enough and then start the notice.
- Accounts learns of a version only from a delivered webhook. A failed delivery leaves accounts on the old versions, and accounts cannot notice it. The sender has to check the response and send again.
- Products must each handle a non-empty `pendingPolicies`: Dashboard with its consent screen, every other product with a redirect to it. Until a product does, its users are not asked there.
- Dashboard's consent modal becomes the consent screen and is the first client. It reads `Me.pendingPolicies` instead of `localStorage`, calls `acceptPolicies` from the browser, links each version's `url` instead of its bundled texts, and drops its version constants. Accounts does not import the `localStorage` records, because no server can confirm them. Unless the operator backfills acceptances, each Dashboard user accepts once more, through the same modal.
- Dashboard's pages call accounts from the browser, so Dashboard needs the public address of accounts. A deployment that sets `REEARTH_ACCOUNTS_ORIGINS` must list Dashboard's origin there.
- Dashboard needs the address of each product that sends users to it, keyed by the product's name. Each of those products needs Dashboard's address.
- While accounts is unreachable, a user with a pending policy can use a product without accepting. The product's log is the only trace of it.
- Dashboard's notice bar can stay as the on-site notice. It can read `Me.upcomingPolicies` instead of a notice that staff enter by hand. That is Dashboard's choice.
- `acceptPolicies` can call the user's issuer. It depends on that issuer when accounts has not marked the address verified and the token does not say enough.
- `pendingPolicies` costs one indexed read of the user's acceptance records per request that asks for it. `acceptPolicies` writes one record per newly accepted type. `policy_versions` grows by one record per published version.
- The user document and its MongoDB schema do not change. Accounts creates the indexes of its new collections when it starts, on both databases, so no migration job has to run before the deploy. On PostgreSQL only the accounts server runs migrations, so it must start once before the admin API reads `policy_notices`.
- A deployment with no pass interval and no scheduled call to the maintenance route sends no bulk mail and deletes no expired records.
- The acceptance records hold user IDs and the `Origin` and `User-Agent` headers, and the outbox can hold email addresses. These are personal data. Only the database can read them. No API exposes them.
- Decision 11 changes local development: verification and reset links appear on stdout only with `REEARTH_DEV=true`. Deployed instances stop writing those links to their logs.
- Decision 10 makes verification and reset mail work in any deployment that sets a provider. A deployment that sets one starts sending these emails to real users, so it should check the templates and sender first.
- reearthx changes, each in its own PR. The first two block parts of this ADR:
  1. Stop logging the recipient's name and address on each send. Until this lands, a provider writes every recipient's address to the logs, so policy notices (decision 9) wait for it.
  2. Build valid MIME in `smtp`: separate headers from the body, add the MIME headers, and encode a non-ASCII subject. Until this lands, accounts does not offer `smtp`.
  3. Return typed errors that mark an error as transient or permanent. Until then accounts treats every error as transient.
  4. Send one message per recipient in `smtp` and `ses`, or reject more than one recipient. Decision 12 already avoids the problem.
  5. Return an error from `NewSES` instead of a nil `Mailer`.
  6. Stop printing the body in `logger`, and fail on an unknown provider name instead of falling back to `logger`.
  7. Add the `cloudflare` provider (decision 10), built from #364 with its review findings fixed.
- Without those changes, accounts can send verification and reset mail with `sendgrid` or `ses`, and recipients' addresses still reach the logs.

## Open question

- How long records in `policy_acceptances` older than the newest per type are kept. The operator's legal team decides. Until then decision 5 applies.
- Whether a product must also refuse API requests while a policy is pending, not only redirect its UI. Each product decides with the operator. Decision 8 keeps accounts out of it.
- Which audience each kind of notice uses, and whether users can opt out of minor-change notices. The operator decides per notice. Decision 9 offers `all` and `owners`.
- How staff resend a notice to the recipients whose records ended `failed`, for example after a provider outage, without resending to those whose records ended `sent` or `unknown`. Until a later change adds this, a repeated request sends nothing, and the failed recipients learn of the version in the product.
