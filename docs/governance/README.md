# Maya Protocol Governance Proposals (PGPs)

A **Protocol Governance Proposal (PGP)** is a written proposal for a change to Maya Protocol that needs node operators to agree. This folder is where PGPs live: one file per proposal, in one format, with its discussion, vote and result on record.

- **How to propose one:** [PROCESS.md](PROCESS.md)
- **The template to copy:** [TEMPLATE.md](TEMPLATE.md)

## What a PGP records

- **What** would change, exactly: mimir keys and values, or code.
- **Why**, with evidence others can check, and which alternatives were considered.
- **Who it affects:** LPs, bond providers, node operators, CACAO and MAYA holders, the developers, and front ends.
- **How it was decided:** the vote and the result.

## Why PGPs

**On THORChain, ADRs (Architecture Decision Records) cover both engineering design and governance decisions;** its development fund was ADR-018. **Maya separates the two:**

- **ADRs,** in [`docs/architecture`](../architecture/), record how the developers build something.
- **PGPs,** here, record decisions that need node operators to agree: what should change, and why.

A Code PGP may point to an ADR for its implementation.

Since mayanode 1.135.0, node operators vote on mimir directly, so many economic and operational decisions now sit with operators. Proposals belong in one public place with a clear path to a vote, so anyone can see why Maya works the way it does.

## Kinds of PGP

| Type          | What it changes                                     | How it takes effect                                                                          |
| ------------- | --------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| **Parameter** | Mimir values that nodes can vote on                 | Directly, when enough Active nodes vote the value                                            |
| **Code**      | Behaviour that needs a new mayanode release         | Nodes signal with `ACCEPT_PGP-xxx`; the developers implement it; nodes adopt it by upgrading |
| **Funds**     | How protocol income or protocol-held funds are used | Usually through code; sometimes by parameter                                                 |
| **Process**   | How governance itself works                         | A signal vote                                                                                |

- **Separate questions belong in separate PGPs,** so each can be decided on its own merits.
- **Emergencies are not PGPs.** Halts and urgent security responses follow their own operator norms and the developers' instructions.

## Index

| PGP | Title     | Type | Status                            |
| --- | --------- | ---- | --------------------------------- |
| 001 | Add Radix | Code | Implemented (Radix since removed) |

**Merged PGPs are never deleted,** whatever their status. A rejected or withdrawn PGP keeps its reasoning on record. A number given to a draft that was never merged is listed as **Withdrawn (not merged)**, with a link to its closed merge request.
