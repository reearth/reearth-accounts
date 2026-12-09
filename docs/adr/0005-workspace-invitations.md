# ADR-0005: Workspace invitations

- **Status:** Proposed
- **Date:** 2026-11-14
- **Deciders:** @pyshx

## Context

A workspace maintainer or owner adds a user to a workspace with `addUsersToWorkspace` (GraphQL) or `POST /api/workspaces/:id/members` (REST). The user becomes a member at once. Nobody asks them. `Member.InvitedBy` records who added them, but a `Member` has no pending state.

Adding a user without consent has these effects:

1. The workspace shows up in the user's workspace list in every product.
2. Other members see that the user belongs to the workspace, with their name and alias. The email stays hidden (ADR-0003).
3. A user cannot refuse to join. They can only leave after the fact.

The add-member call takes user IDs, so a product first looks up the user by email and then adds them. A person with no account cannot be added at all.

Every product's member settings call the add-member API: Dashboard, CMS, Flow and Visualizer, through their own GraphQL resolvers, through reearthx `accountproxy`, or over REST. Changing what the call does breaks those screens unless the products change first.

Not every membership is a person's choice:

- An integration joins through `addIntegrationToWorkspace`. It is not a person.
- SCIM provisioning adds members on behalf of an enterprise identity provider, which is the authority for that organization.
- Signup creates a personal workspace with the new user as owner.

Facts in accounts that shape the decisions:

- A workspace can have several owners (#383).
- A service caller (ADR-0002) cannot add a member today, because `Member.InvitedBy` is a user ID.
- Accounts has a hook for a member limit but enforces none.
- Accounts keeps one verified flag per user. It does not record which address was verified, so the flag does not prove that the user's current email is theirs. Many users created through an identity provider or SCIM have no verified flag.
- Accounts stores email addresses as given, while its unique email index ignores case.
- Accounts cannot send mail today. ADR-0004 adds the mail path that the invitation email uses.
- On MongoDB without a replica set, two writes are not atomic. A member edit saves the whole workspace document, so two concurrent edits can drop one of them.

## Decision

1. **An invitation is its own record, not a kind of member.** Accounts stores invitations in `workspace_invitations`. Each record has an ID, the workspace ID, the invitee (a user ID or an email address), the role, the inviting user, the creation time, the expiry time, the state, the response time, and the time the member was added. A user becomes a member only when they accept. `Member` gets no pending state, so every reader of `Workspace.members` stays correct without a change. A member added by an invitation keeps its ID (`Member.InvitationID`), and the workspace keeps the IDs of the invitations that have added a member (decision 2).

2. **An invitation moves through five states, and each answer is one conditional change.**
   - `pending` is the state at creation.
   - `accepted`, `declined`, `expired` and `revoked` are final.
   - A `pending` invitation past its expiry time reads as `expired`.
   - Accept, decline, revoke and expiry each change the record from `pending` with one conditional write, so when two of them race, one wins and the other fails.
   - Accepting changes the invitation first and adds the member second. The first write records the accepting user's ID on the invitation, and every later step adds that user, so a repair never matches an email address again. The member is added with an update that adds only that member if absent, not by saving the whole workspace, so two invitees accepting at once both become members.
   - The member update is conditional on the invitation ID. In one workspace update, accounts adds the member with `Member.InvitationID` set and appends the invitation ID to the workspace's list of consumed invitation IDs, and it makes the update only when that list does not hold the ID. When the user is already a member, for example through a second invitation, the update appends the ID and leaves the member as it is, and the invitation is finished like any other. Removing a member or leaving does not take the ID off the list. A retry or repair after a removal therefore finds the ID consumed and adds nobody. The list holds one ID per accepted invitation and is deleted with the workspace.
   - After the member is added, accounts records the time on the invitation. Accepting an `accepted` invitation that has no such record runs the conditional member update and records the time, even after the expiry time, so a stop between the two writes can be repaired. Once the record exists, accepting again does nothing, so a member who was removed or who left cannot rejoin with an old invitation.
   - The maintenance pass of ADR-0004 decision 13 also finishes an `accepted` invitation that has no member-added time and is older than one minute, with the same two writes. A user who stopped between the two writes does not need the invitation ID to finish it.
   - A workspace has at most one `pending` invitation per invitee, enforced by a unique index. An email invitee is compared in lower case. Inviting the same person again replaces the role, the inviter and the expiry time of that invitation and does not create a second one. An invitation past its expiry is closed as `expired` first, so the new one is a new record.

   ```mermaid
   stateDiagram-v2
       [*] --> pending: invite
       pending --> pending: invite again, new role and expiry
       pending --> accepted: invitee accepts
       pending --> declined: invitee declines
       pending --> revoked: a member revokes
       pending --> expired: expiry time passes
       accepted --> accepted: accept again before the member was added
       accepted --> [*]: deleted after the retention period
       declined --> [*]: deleted after the retention period
       revoked --> [*]: deleted after the retention period
       expired --> [*]: deleted after the retention period
   ```

3. **An invitation expires after seven days by default.** `REEARTH_ACCOUNTS_INVITATION_TTL` sets the default (`168h`). The inviter can pass `expiresIn` between one hour and 30 days. Accepting a `pending` invitation after its expiry fails with `invitation expired`. The repair in decision 2 is not an acceptance, so expiry does not stop it.

4. **The add-member rules apply when the invitation is created.** Inviting needs the same permission as adding a member today. Only an owner can invite someone as `owner`.
   - Accounts enforces no member limit today. If a deployment configures one, it counts members, `pending` invitations, and `accepted` invitations that have no member-added time and whose user is not yet a member when an invitation is created, and members when one is accepted.
   - Acceptance gives the invitee the invitation's role and sets `Member.InvitedBy` to the inviting user.
   - An invitation to a deactivated workspace cannot be accepted.

5. **An invitee sees only what they need to decide.** Before accepting, the invitee sees the workspace name, the inviter's name, the role and the expiry time. They do not see the members, the projects or any other workspace data. The invitee's view is its own type, so a resolver cannot return the workspace by mistake. Accounts reads the workspace for that view and for acceptance only.

   Members who can invite see the workspace's invitations. `Workspace.invitations` returns `[]` to anyone else. This is a permission check on the list, because no ADR-0003 visibility level means "members who can invite". Those members see the invitee's email only when the invitation was made by email, because the inviter typed it. An invitation made by user ID shows the invitee's name.

6. **A person without an account can be invited by email.**
   - The inviter passes an email address instead of a user ID. Accounts stores it in lower case and looks nobody up, so the response is the same whether or not an account has that address. Other APIs that find a user by email are unchanged.
   - Accounts records each address it verifies for a user in `verified_emails`: the user ID, the address in lower case, how it was verified, and when. It records an address in two cases:
     - The user confirmed a code that accounts sent to that address.
     - At sign-in, the identity provider reported its own address for that login as verified, and that address equals the user's email. An address the caller supplies is never recorded on the provider's word.
   - A signed-in user sees and can accept an invitation for an address when their current email, in lower case, is recorded for them in `verified_emails`. Changing the email leaves the old record behind, so the new address needs its own verification.
   - The existing verified flag counts for nothing here, because it does not say which address it was for. A user verified before this ADR verifies again, by code or through the identity provider, before an invitation by email reaches them.
   - Accounts matches the address each time the user lists or answers invitations. Nothing is attached to the user, so no step runs when an address becomes verified.
   - An address that SCIM provisions is never recorded, because a workspace's SCIM token can provision any address.
   - An invitation by email and one by user ID for the same person can both be `pending`. Accepting one makes the other fail with `user already joined`.

7. **The invitee learns of an invitation by email and in the product.** This ADR decides the invitation email. ADR-0004 decides how accounts sends mail, and this decision uses it: the provider settings (decision 10), no sending without a provider (decision 11), one recipient per message (decision 12), the outbox and its passes (decision 13), and the embedded templates (decision 14).
   - **Recipient.** An invitation by user ID goes to that user's current email, read when the email is sent. An invitation by email goes to the address the inviter typed.
   - **Content.** The email names the workspace, the inviter, the role and the expiry time, the same facts the invitee sees in decision 5. It links to `REEARTH_ACCOUNTS_INVITATION_URL` with the invitation ID. The link is not a credential, so the invitee must sign in as the invited user to accept. The email carries no other workspace data.
   - **Language.** An existing user gets the email in their `lang`. A person without an account gets it in the inviter's `lang`. Either falls back to English.
   - **Sender.** The sender is the accounts sender from ADR-0004 decision 10, not the inviter. The inviter's name appears only in the text.
   - **When.** Accounts queues the email with the key `invitation:<id>:<hour>`, where `<hour>` counts the hours since the invitation was created. It sends it in the request that created the invitation, after the write commits. If that send fails, later passes retry it. A queued email is not sent once the invitation is no longer `pending`.
   - **Resend.** An inviter can resend the email, and inviting the same person again also sends it. Within one hour of the invitation's life the key is the same, so only the first sends.
   - **Without a provider.** Accounts sends no email, and the invitee finds the invitation in a product.
   - `Me.workspaceInvitations` lists the signed-in user's `pending` invitations, so a product can show them without the email.

   An invitation by email to a person without an account moves like this:

   ```mermaid
   sequenceDiagram
       actor I as Inviter
       participant P as Product
       participant Acc as Accounts
       actor V as Invitee
       I->>P: Invite an email address as writer
       P->>Acc: inviteUsersToWorkspace
       Acc->>Acc: Store a pending invitation for the address
       Acc-->>V: Invitation email
       V->>Acc: Sign up and verify the address
       V->>P: Open the link and sign in
       P->>Acc: Me.workspaceInvitations
       Acc->>Acc: Match the verified address
       Acc-->>P: Workspace name, inviter, role, expiry
       V->>P: Accept
       P->>Acc: acceptWorkspaceInvitation(id)
       Acc->>Acc: Mark accepted, check the member limit, add the member
   ```

8. **Only the invitee answers, and any member who can invite can revoke.**
   - GraphQL mutations:
     - `inviteUsersToWorkspace(input: {workspaceId, invitees: [{userId | email, role}], expiresIn})`
     - `acceptWorkspaceInvitation(id)` and `declineWorkspaceInvitation(id)`
     - `revokeWorkspaceInvitation(id)` and `resendWorkspaceInvitation(id)`
   - GraphQL queries: `Workspace.invitations` and `Me.workspaceInvitations`.
   - REST (ADR-0001):
     - `POST`, `GET` and `DELETE` on `/api/workspaces/:id/invitations[/:invitation_id]`.
     - `POST /api/workspaces/:id/invitations/:invitation_id/resend`.
     - `GET /api/users/me/invitations`.
     - `POST /api/users/me/invitations/:id/accept` and `POST /api/users/me/invitations/:id/decline`.
   - A service caller (ADR-0002) cannot invite, as it cannot add a member today. It cannot accept or decline for a user.

9. **Integrations, SCIM and signup skip consent.** `addIntegrationToWorkspace`, SCIM provisioning and the personal workspace created at signup add members directly, as they do today. SCIM still finds an existing user by email without checking verification. This ADR does not change that.

10. **The existing add-member API keeps working, and a setting changes what it does.** `REEARTH_ACCOUNTS_WORKSPACE_INVITATIONS` is `off` by default.
    - With `off`, `addUsersToWorkspace` and `POST /api/workspaces/:id/members` add users at once, as today.
    - With `on`, both create invitations instead. The returned workspace does not list the invitees. A new `invitations` field on `AddUsersToWorkspacePayload`, and on the REST response, returns the created invitations. `addIntegrationToWorkspace` returns the same payload type, and its `invitations` is always empty.
    - The invitation API in decision 8 works with either value.
    - `addUsersToWorkspace` is marked `@deprecated` when the invitation API ships.
    - The rollout has four steps:
      1. Accounts ships the invitation API with the setting `off`.
      2. Each product moves its member screen to `inviteUsersToWorkspace` and shows pending invitations, the accept page and the decline action. A product that enforces a member limit moves it into the member-limit hook of decision 4 before it ships this step.
      3. The operator sets `on` after every product it runs has shipped step 2.
      4. A later ADR removes direct user adds from the add-member API.

11. **Invitations are deleted after they end.** The passes in ADR-0004 decision 13 delete an invitation in a final state after `REEARTH_ACCOUNTS_INVITATION_RETENTION` (default `2160h`).
    - Deleting a workspace deletes its invitations. A workspace is deleted on its own, and also when its last owner deletes their account, so both paths delete them.
    - Deleting a user deletes the invitations addressed to them by user ID, the invitations addressed to their current email when it is recorded for them in `verified_emails`, and their `verified_emails` records. Invitations they sent stay with the workspace and show no inviter name.

## Consequences

- Nothing changes for products until the operator sets `REEARTH_ACCOUNTS_WORKSPACE_INVITATIONS=on`.
- With `on`, a product that adds a user and then acts on the new member at once, for example by giving them a project role, fails, because the user is not a member yet. Each product must check this before step 3.
- With `on`, a product that has not done step 2 tells its users that someone was added when they were only invited. Step 3 waits for every product for this reason.
- With `on`, a member limit that a product checks before it calls add-member stops working. Dashboard checks paid seats that way. The check then runs when the invitation is created, against members only, and the invitee accepts at accounts without passing the product. Several invitations can pass one check, and all of them can be accepted. Before a product ships step 2, such a limit moves into the member-limit hook of decision 4, which counts `pending` invitations and unfinished acceptances at creation and members at acceptance.
- With `on`, a product that copies membership from its own team model into accounts creates invitations instead of members, and the two drift apart. That product already decided the membership, as SCIM does. Before step 3 it needs a direct-add path like SCIM's (open question).
- With `off`, the only visible change is the new `invitations` field. GraphQL clients select the fields they read, and the REST clients decode JSON without rejecting unknown fields, so adding the field breaks none of them.
- reearthx `accountproxy` and `pkg/gqlclient` need the new operations before products can use them.
- Existing members are not affected. No backfill is needed.
- An invitation by email to an existing user stays out of their list until accounts records their current address in `verified_emails`, through a code or through the identity provider.
- Other member edits still save the whole workspace on MongoDB without a replica set, as they do today. A concurrent edit can drop a member who just accepted, or bring back one who was just removed. Such a save can also drop an invitation ID that was just added to the consumed list. Decision 2 does not repair a drop after the member was added, because it cannot tell a drop from a removal. The inviter invites again instead.
- Invitations by email hold addresses of people who may never sign up. Decision 11 bounds how long accounts keeps them.
- Invitation emails need a mail provider (ADR-0004 decision 10). Without one, an invitee learns of an invitation only by opening a product.
- `REEARTH_ACCOUNTS_INVITATION_URL` points at one acceptance page shared by all products. The operator chooses which product hosts it.

## Open question

- Whether seven days suits every product, or whether some need a longer default. Product owners decide before step 3.
- Whether the inviter is told when an invitee declines. Decision 2 records the answer, and only members who can invite see it in `Workspace.invitations`.
- How a product that copies membership from its own team model adds members once the setting is `on`: a direct-add permission like SCIM's, or a move to invitations in its own flow. That product's owners decide before step 3.
- Whether a service caller should be able to invite. It would need an inviter that is not a user, because `Member.InvitedBy` is a user ID. The product that needs it decides, in a later ADR.
- Whether every identity provider connection reports a verified email that accounts can trust. Until one does, its users must confirm an address with a code before an invitation by email reaches them.
- Whether the existing verified flag should also stop counting for password sign-in when it no longer matches the current address. This ADR uses `verified_emails` only for invitations.
