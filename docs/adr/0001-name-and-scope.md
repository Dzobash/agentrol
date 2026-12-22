# 0001: Name and scope

Status: Accepted (owner, 2026-12-22)

## Context

The agent rules and model routing lived in one project and were needed in several. They
depend on a quota tool that was not under version control. The goal is to use every paid AI
subscription as fully and evenly as possible.

## Decision

- The project is called **agentrol** (agent + control), like its sister projects.
- It holds the master copies of `AGENTS.md` (Sections 1–8) and `.agents/routing.md`, the
  owner's guide, and the quota tool. Other projects receive copies.
- The repository starts private and may become public later. It must contain no private data.

## Other options

- **crewtrol:** close to an existing product called Crew Control.
- **routrol:** covers only the routing, and is easily confused with router control.
- **Keep the quota tool separate:** a second repository to maintain, although the rules do
  not work without the tool.

A quick web search on 2026-12-22 found no other project named agentrol. This was not a
trademark search.

## Consequences

Changes are made here first and then copied to other projects by hand. Look at this again
if the copies start to differ.
