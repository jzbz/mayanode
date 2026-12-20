# How a PGP works

## 1. Lifecycle

**Draft → Discussion → Vote → Accepted / Rejected / Withdrawn → Implemented**, and later possibly **Expired**, **Amended** or **Superseded**.

| Status               | Meaning                                                                    |
| -------------------- | -------------------------------------------------------------------------- |
| Draft                | Written to the template, in a draft merge request; not yet sponsored       |
| Discussion           | Sponsored and merged; discussed in its own thread for at least **14 days** |
| Vote                 | The vote keys and window are announced                                     |
| Accepted / Rejected  | The result, recorded with the date, the block height and the count         |
| Withdrawn            | The author withdrew it; the reasoning stays on record                      |
| Implemented          | Live on mainnet (the release or block height is recorded)                  |
| Expired              | A time-limited PGP that wasn't renewed                                     |
| Amended / Superseded | Changed by a later vote, or replaced by a later PGP (linked)               |

## 2. Submitting a PGP

1. **Raise the idea** in [Maya's Discord](https://discord.gg/mayaprotocol), in [#general](https://discord.com/channels/915368890475880468/926331975160168448). Rough ideas are welcome there.
2. **Write it up and open a draft merge request.**
   - Copy [`TEMPLATE.md`](TEMPLATE.md) to `pgp-xxx-<short-title>.md` and open a **draft merge request** adding it to this folder.
   - **A maintainer confirms the PGP's number** in the merge request once the draft follows the template, or says there what's missing. If neither happens within 7 days, the author may take the next free number and say so in the merge request. Nobody votes before the number is set.
   - **Numbers are never reused,** including those of drafts that were closed or withdrawn, because `ACCEPT_` votes stay stored under a number and would count towards any later proposal that reused it.
   - Share the link in #general.
   - **The merge request is the official text;** comments on its wording can go there.
3. **Find a sponsor** (§3). Anyone may author a PGP, but only Active nodes vote. Once an Active node sponsors it:

   - a maintainer checks the sponsorship, records it in the PGP's header, and merges it;
   - a Discord moderator opens a **dedicated discussion thread** for it in the PGP section.

   **Merging records the proposal; it does not approve it.** Approval is the vote. A draft that finds no sponsor stays a draft, and its author can withdraw it at any time. A draft closed without merging keeps its number: the index lists it as **Withdrawn (not merged)**, with a link to the closed merge request.

   **Maintainers keep the records; they don't judge proposals.** They confirm numbers for drafts that follow the template and merge sponsored PGPs. Any refusal is explained in the merge request.

4. **Discuss it** in that thread for at least **14 days** from the sponsorship. Changes go through merge requests, and each one is noted in the PGP's changelog.
5. **Open the vote:** announce the exact keys and values, the threshold, the window, and the commands operators need.
6. **Record the result** (§4), then track implementation until it is live.

**Code is optional; feasibility isn't.** A PGP specifies what should happen, not the code, but it should show how it could be built and that it's straightforward: what it touches, roughly how big the change is, and whether it needs a release. A basic feasibility review against the current code is enough. The developers, or any contributor, implement an accepted Code PGP. An author may add implementation notes or a merge request, but nobody needs to code in order to propose.

## 3. Sponsorship

**An Active node sponsors a PGP by voting `ACCEPT_PGP-xxx` = 1** for the PGP's number, once a maintainer has confirmed it.

**Why:** sponsorship is the gate into the PGP section. Without it, someone has to judge which proposals deserve the network's time: a maintainer or a moderator. Sponsorship replaces that judgment with an open rule: **if one Active node backs a proposal, it goes forward.**

- **It costs the sponsor one mimir vote,** the same yes it would cast later.
- **It lets an operator back a proposal without a Discord identity.**
- **It gives moderators a clear trigger** for opening a thread, so the PGP section holds only proposals that some node supports.

**How it's recorded:**

- **The vote is signed by the node and public** at `/mayachain/mimir/nodes_all`. It shows the node's address, not who runs it.
- **The PGP's header records the sponsoring node's address suffix** (its last four characters) and the block height of the vote. A maintainer checks both before merging.
- **The sponsoring vote also counts as a yes.** Like any vote, it can be changed later.
- **Operators who are happy to be known** may also say so in the PGP's thread.
- **When Maya supports a node-signed relay** (as THORChain's `make relay`), it becomes the preferred way to endorse PGPs and comment on them without a Discord identity.

## 4. Voting

- **Every PGP is accepted by a signal vote on `ACCEPT_PGP-xxx` = 1.**
  - **For a Parameter PGP,** nodes then vote the actual keys.
  - **For a Code PGP,** nodes vote any new keys once the release is live, with the values the PGP specified.
  - **A change nodes could make directly by vote,** such as switching off a feature, still benefits from a PGP when it's significant: one written record of why, and a coordinated vote.
- **Threshold:** two-thirds of Active nodes, rounded up (36 of 54, for example), for `ACCEPT_` signals and for economic keys. Each PGP states the threshold for its keys; the developers' node-mimir instructions are the reference.
- **Only Active nodes' votes count.** A node that churns out keeps its stored vote, but the vote doesn't count while the node isn't Active. **Churns don't clear `ACCEPT_` votes or votes on economic keys.**
- **Operational keys are different:** halts, pauses, and other keys the developers class as operational, such as `MINTSYNTHS` and `TRADEACCOUNTSENABLED`. They pass on a plurality of at least `OperationalVotesMin` votes, not two-thirds, and every churn clears their votes (the value stays). A Parameter PGP that touches one says so, and plans for operators re-voting after each churn.
- **The result is read from the votes when the window closes:** a PGP is accepted if at least two-thirds of the nodes Active at that block have a standing vote of 1. The block height and the count are recorded in the PGP.
  - **Why the votes, not the stored value:** once the threshold is reached, the value is written to mimir and stays there even if votes change later, and an admin key can also write an `ACCEPT_` value directly. The votes at `/mayachain/mimir/nodes_all` are what show node support.
- **Votes can be changed at any time** during the window.
- **Each vote is a transaction.** It costs the network fee (0.2 CACAO by default), paid from the node address's own CACAO balance, so keep a little there.
- **Keys:** letters, digits, `-` and `_` only; no full stop (".").
- **Admin keys:** a PGP that touches a key the developers' admin keys can still set says so, and asks the developers to state their position.
- **LPs and holders don't vote on chain.** A PGP may include an off-chain community poll, reported next to the node vote.

## 5. Rules of conduct

- **Disclose your interests.** The author states the direction of their interests, for example "I run Maya nodes and provide liquidity, so this would benefit / cost me." A sponsor who chooses to be known does the same. **Nobody has to reveal their holdings or which nodes they run.**
- **No doxxing.** Refer to other users' positions only in aggregate.
- **No exploit details.** Security weaknesses go privately to the developers first.
- **Use numbers others can check:** chain reads, with the block height or date, and their source.

## 6. Amendments

- **A material change** (a different value, scope, or use of funds) needs a new vote: a new PGP, or a new version with its own key, such as `ACCEPT_PGP-002-V2`.
- **A clarification** goes into the changelog. It stands unless someone objects within 7 days; if anyone objects, it needs a vote.
