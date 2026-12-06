# Atlas Documentation — Audit & Improvement Proposal

**Date:** 5 December 2026  
**Project:** Atlas  
**Status:** Recommendations for review; implementation verification pending

## 1. Executive summary

Atlas has a solid early-stage documentation foundation, with dedicated framework guides, provider guides, CLI reference and internals. However, its documentation does not yet communicate the full depth of its deterministic orchestration, self-healing builds, structured patches, bounded retries, workspace resolution and deployment recovery.

The recommendation is to retain the current website design while expanding its information architecture, correcting inconsistencies, documenting safety guarantees and providing reproducible examples. Prioritize correctness and discoverability over page count.

**Sources reviewed in the preceding audit:** [Documentation](https://atlas.yashh56.dev/docs), [repository and README](https://github.com/Yashh56/atlas), [CLI reference](https://atlas.yashh56.dev/docs/commands). This report consolidates that audit; it is not a new source-code audit. Findings about discrepancies are candidates for verification against the current branch and released version. No Atlas commands or integration tests were executed for this report.

## 2. Current-state assessment

The preceding audit identified 14 pages across four categories:

| Category | Pages |
|---|---|
| Getting started | Introduction, Getting started, Commands |
| Guides | React, Next.js, Express, Django |
| Providers | Netlify, Railway, Render, Vercel |
| Internals | Architecture, Credentials auth, State management |

### Qualitative assessment

| Area | Subjective depth / 10 | Improvement opportunity |
|---|---:|---|
| CLI reference | 8.5 | Per-command reference, exit codes, JSON schemas |
| Getting started | 7 | Reproducible first deployment and repair |
| Architecture | 7 | State transitions, contracts, failure paths |
| State management | 6.5 | Schemas, lifecycle, recovery examples |
| Credentials | 6 | Precedence, storage and threat model |
| Framework guides | 5.5 | Detection, overrides, limitations, errors |
| Provider guides | 5.5 | Lifecycle, capabilities and rollback |
| Introduction | 5 | Use cases, design philosophy, non-goals |

Overall subjective assessment: **6.5/10**. These scores are editorial judgments, not measured benchmarks.

## 3. Documentation issues and corrective actions

All issues below originate from the preceding documentation review. Verify against the current source and release before publishing corrections.

| ID | Priority | Reported issue | Recommended correction / acceptance criterion |
|---|---|---|---|
| DOC-01 | High | Railway is documented as a provider but listed as planned in README. | Establish released versus experimental support; align README, docs and provider registry. |
| DOC-02 | High | Django has a guide but is listed as planned in README. | Distinguish detection, build, repair and deployment support; verify with fixtures. |
| DOC-03 | High | README claims secrets are never written to plaintext files, while docs describe a `0600` file fallback. | Verify storage format and permissions. Explain that permissions alone are not encryption. Align all security claims. |
| DOC-04 | High | Next.js guide describes automatic remote environment injection, while command reference describes synchronization as planned for v0.3.0. | Separate local environment handling, remote synchronization and manual provider configuration; label release availability. |
| DOC-05 | High | Architecture describes Git-based and snapshot-based restoration without clear boundaries. | Document exactly what is restored, when, by which mechanism, and how dirty workspaces are preserved. |
| DOC-06 | Medium | Railway guide references `atlas logs`, absent from the command reference. | Verify command registration; document supported syntax or remove unsupported examples. |
| DOC-07 | High | Credential fallback is described as encrypted without explaining key management. | Verify encryption at rest, key source, storage, rotation and failure behavior. Remove unsupported claims. |
| DOC-08 | Medium | Framework detectors described in architecture exceed the README support table. | Publish a tested capability matrix rather than treating detection as full support. |
| DOC-09 | Medium | Pipeline tools are described as pure functions despite filesystem, subprocess and network side effects. | Describe explicit input/output contracts and side effects instead. |

### Verification procedure

For each issue, identify the relevant documentation file, Go implementation, test and release version. Record the evidence in the PR. If behavior cannot be verified, mark it unsupported or unknown rather than guessing. Add regression checks where practical.

## 4. Proposed information architecture

The following is a target inventory, not a requirement to publish every page immediately. It contains 59 candidate pages; consolidate related topics to reach roughly 45–50 pages if appropriate.

```text
Getting Started
  Introduction
  Why Atlas?
  Installation
  Quickstart
  First self-healing deployment
  System requirements
Core Concepts
  Deployment lifecycle
  Framework detection
  Self-healing builds
  Deterministic orchestration
  Approval and safety gates
  Sessions and state
  Health checks and rollback
Configuration
  atlas.yaml reference
  Project configuration
  Environment variables
  LLM configuration
  Custom build and test commands
  Configuration precedence
Guides
  React / Vite
  Next.js
  Express
  Django
  Monorepo deployments
  GitHub Actions
  Headless deployments
  Local LLMs
Deployment Providers
  Provider comparison
  Vercel
  Netlify
  Render
  Railway
AI & Repair Engine
  How FixCode works
  Context construction
  Structured patch generation
  Retry and stuck-loop detection
  Custom repair skills (verify availability)
  Coding agents (future)
CLI Reference
  Command overview
  Build, test and deploy
  Credentials and models
  Doctor, audit and status
  JSON output and exit codes
Internals
  Architecture overview
  Orchestrator state machine
  Workspace resolution
  Tool interfaces
  Provider interfaces
  State schemas
  Security model
Troubleshooting
  Installation issues
  Authentication failures
  Build and repair failures
  Deployment and health check failures
  FAQ
Contributing
  Development setup
  Adding a framework detector
  Adding a deployment provider
  Testing and release process
```

Separate tutorials (learning), how-to guides (tasks), reference (exact behavior) and explanations (concepts). Preserve existing URLs with redirects if pages move.

## 5. Detailed content specifications

### 5.1 Introduction and onboarding

Explain the problem Atlas solves, intended users, supported environments, local versus remote responsibilities, design philosophy and non-goals. Include prerequisites, installation verification, provider and LLM authentication, a minimal example and cleanup instructions. The quickstart should be reproducible from a fresh machine and specify expected cost or external account requirements.

### 5.2 Self-healing builds (flagship page)

Document build log capture, context construction, file selection, repair skills, structured LLM responses, patch validation, snapshots, retries, repeated-error detection, failure restoration and limitations. Explain why a passing build is not proof of semantic correctness.

```mermaid
flowchart TD
    A[Execute build] --> B{Build passed?}
    B -->|Yes| C[Continue verification]
    B -->|No| D[Construct diagnostic context]
    D --> E[Request structured repair]
    E --> F[Validate and apply patch]
    F --> G[Rebuild and compare failure signatures]
    G --> H{Outcome}
    H -->|Passed| C
    H -->|Retry allowed| D
    H -->|Exhausted or unsafe| I[Restore according to policy and fail]
```

Conceptual diagram; confirm exact transitions in source.

Illustrative broken source:

```tsx
const username: string = 123;
export default function App() {
  return <h1>{username}</h1>;
}
```

Illustrative compiler output: `TS2322: Type 'number' is not assignable to type 'string'.`

Illustrative repair payload (not a verified API schema):

```json
{
  "file_path": "src/App.tsx",
  "old_str": "const username: string = 123;",
  "new_str": "const username: string = \"123\";",
  "reasoning": "Resolve the TypeScript type mismatch."
}
```

```diff
- const username: string = 123;
+ const username: string = "123";
```

Replace this example with actual captured output and the real response schema. Include an unsuccessful repair example, retry exhaustion and recovery. Explain that the intended value must be validated by the developer or tests.

### 5.3 Orchestrator and architecture

```mermaid
flowchart TD
    A[Initialize and preflight] --> B[Analyze project and workspace]
    B --> C[Validate Git state]
    C --> D[Build]
    D -->|Failure| E[Bounded repair]
    E -->|Retry| D
    E -->|Exhausted| F[Restore and fail]
    D -->|Success| G[Optional tests]
    G --> H[Approval gate]
    H --> I[Deploy]
    I --> J[Health check]
    J -->|Pass| K[Complete]
    J -->|Fail| L[Recovery or rollback]
```

This is a proposed explanatory model, not an exact state-machine specification. Extract actual state names, transition conditions and optional stages from Go source. For each state document inputs, outputs, side effects, invariants, failure conditions, retry policy and cancellation behavior. Explain the package boundaries and how provider and tool interfaces interact. Add sequence diagrams for successful deployment, repair exhaustion and provider failure.

### 5.4 Configuration reference

Give `atlas.yaml` a dedicated schema reference. For every field document type, required status, default, allowed values, validation, equivalent CLI flag, version introduced and examples. Cover precedence among CLI flags, YAML, local configuration, environment variables and defaults; derive the actual order from source.

Illustrative configuration only — verify every key and value before publication:

```yaml
provider: vercel
action: test-and-deploy
model: anthropic
strict_env: true
build:
  command: pnpm run build
  output_dir: dist
test:
  command: pnpm run test:ci
health_check:
  path: /api/health
  status: [200, 204]
  timeout: 15s
```

| Candidate field | Type | Intended explanation |
|---|---|---|
| provider | string | Deployment target |
| action | enum | Pipeline mode |
| model | string | LLM selection |
| strict_env | boolean | Environment auditing |
| build.command | string | Build override |
| build.output_dir | string | Artifact directory |
| test.command | string | Test override |
| health_check.path | string | Verification endpoint |
| health_check.status | integer array | Accepted HTTP statuses |
| health_check.timeout | duration | Request timeout |

Include minimal, full, monorepo and CI configurations plus invalid configuration examples. Do not document unsupported fields as implemented.

### 5.5 Security and trust model

```mermaid
flowchart LR
    subgraph Local[Developer machine]
        A[Atlas CLI] --> B[Workspace]
        A --> C[Credential storage]
        A --> D[Session state and logs]
    end
    A -->|Repair context| E[LLM provider]
    A -->|Deployment request| F[Cloud provider]
```

Document the actual trust boundaries and data flows. Address credential storage and precedence, encryption versus permissions, source-code disclosure, secret redaction, environment inheritance, filesystem access, symlinks and path traversal, subprocess isolation, network access, prompt injection, dirty Git workspaces, approval gates and rollback limitations. Explain what data is sent externally and retained locally. Clearly distinguish verified guarantees, best-effort controls and known limitations. Avoid calling a working-directory restriction a security sandbox.

### 5.6 Framework and provider guides

Use a consistent template: support status, prerequisites, detection rules, package manager and build strategy, artifact directory, environment configuration, deployment compatibility, example commands, expected output, common failures and limitations.

Publish a matrix derived from integration tests. The following is a verification worksheet, not a support claim:

| Framework | Detection | Build | Repair | Deployment |
|---|---|---|---|---|
| React / Vite | TBD | TBD | TBD | TBD |
| Next.js | TBD | TBD | TBD | TBD |
| Express | TBD | TBD | TBD | TBD |
| Django | TBD | TBD | TBD | TBD |
| FastAPI | TBD | TBD | TBD | TBD |
| Go | TBD | TBD | TBD | TBD |
| Astro | TBD | TBD | TBD | TBD |
| SvelteKit | TBD | TBD | TBD | TBD |

For each provider (Vercel, Netlify, Render, Railway), verify static hosting, SSR, backend services, database provisioning, authentication, environment synchronization, rollback, monorepo support and deployment status polling. Use explicit labels: supported, experimental, planned, unsupported or unverified.

### 5.7 CLI reference and state management

For every registered command include synopsis, arguments, flags, defaults, examples, exit codes, stdout/stderr behavior, JSON output schema, side effects and failure cases. Verify command availability from Cobra registration. Document session locations, schemas, IDs, lifecycle, persistence, retention, resume behavior, concurrent runs and recovery from corrupt or interrupted state. Redact secrets in sample state files.

### 5.8 CI/CD, monorepos and troubleshooting

Provide a tested GitHub Actions workflow with least-privilege credentials, non-interactive execution, exit-code handling, artifact/log collection and approval strategy. Explain workspace selection, root versus package directories, shared dependencies and build context for monorepos. Troubleshooting entries should follow symptom → cause → diagnostic command → resolution → verification, covering installation, authentication, build failures, invalid patches, retry exhaustion, deployment and health checks.

### 5.9 Future coding-agent integrations

Keep Claude Code, Codex and Antigravity in a clearly labeled roadmap until implemented. Once released, document agent installation, supported versions, authentication, permissions, isolation, event streaming, timeouts, cancellation, cost and retry budgets, diff validation and independent rebuilds. Preserve native FixCode documentation. Atlas should remain responsible for verification and deployment decisions. Do not claim agent capabilities or subscription eligibility without checking current official documentation and testing the adapter.

## 6. Current versus target

| Area | Current audit | Target |
|---|---|---|
| Navigation | 4 categories, 14 pages | 10 categories, approximately 45–50 focused pages after consolidation |
| Onboarding | Basic setup | Reproducible end-to-end tutorial |
| Configuration | Embedded in CLI reference | Complete schema and precedence |
| AI repair | Architecture subsection | Dedicated lifecycle, examples and limits |
| Architecture | Package descriptions | Contracts, diagrams, invariants and failure paths |
| Security | Credential management | Verified threat model and data flow |
| Troubleshooting | Scattered | Dedicated symptom-based reference |
| CI and monorepos | Brief coverage | Tested task-oriented guides |
| Compatibility | Inconsistent support descriptions | Test-backed capability matrices |
| Contributors | Limited | Extension, testing and release guides |

## 7. Implementation roadmap

### Phase 1 — Correctness and trust (highest priority)

- [ ] Resolve DOC-01 through DOC-09 against source and release artifacts.
- [ ] Publish self-healing builds page with captured successful and unsuccessful examples.
- [ ] Publish security model with verified guarantees and limitations.
- [ ] Publish `atlas.yaml` schema and precedence reference.
- [ ] Add a reproducible broken-app deployment tutorial.

### Phase 2 — Adoption and usability

- [ ] Publish monorepo guide.
- [ ] Publish tested GitHub Actions and headless deployment guides.
- [ ] Expand architecture and state diagrams.
- [ ] Add framework and provider capability matrices.
- [ ] Publish troubleshooting and error reference.

### Phase 3 — Reference and maintainability

- [ ] Split CLI reference into focused pages.
- [ ] Add session schemas and recovery examples.
- [ ] Add contributor and extension guides.
- [ ] Introduce generated references and documentation CI.
- [ ] Add version labels, redirects and navigation checks.
- [ ] Document external coding agents only as they become supported.

## 8. Documentation engineering and quality gates

Generate command references from Cobra registrations and flags, configuration references from Go types and validation rules, JSON schemas from actual response types, and compatibility tables from test results. Capture terminal examples from deterministic broken-project fixtures. Generate release notes from release metadata with editorial review.

Recommended CI checks: broken internal links, Markdown lint, generated-reference drift, YAML example validation, executable CLI snippets, secret scanning, integration fixture outcomes and documentation changes for public behavior changes. Pin tool versions for reproducibility and avoid executing untrusted examples with production credentials.

Definition of done for each page:

- [ ] Claims match the targeted release and source implementation.
- [ ] Commands and configuration examples are tested or explicitly illustrative.
- [ ] Prerequisites, expected output, failure cases and limitations are included where relevant.
- [ ] No credentials or sensitive logs appear in examples.
- [ ] Related pages are linked and moved URLs redirect correctly.
- [ ] Planned functionality is clearly distinguished from shipped functionality.

Measure documentation success through quickstart completion, time to first deployment, broken-link count, reference drift, fixture pass rates and recurring support questions. Establish a baseline before setting numerical targets.

## 9. Reference documentation to study

- [Docker](https://docs.docker.com/) — tutorials, CLI and configuration reference structure.
- [Terraform](https://developer.hashicorp.com/terraform/docs) — providers, state, lifecycle and configuration precedence.
- [Kubernetes](https://kubernetes.io/docs/) — concepts, subsystem boundaries and troubleshooting.
- [Claude Code](https://code.claude.com/docs/en/overview) — AI workflows, permissions and headless execution.
- [Vercel](https://vercel.com/docs) — framework guides and deployment onboarding.

These are editorial inspirations, not a fresh comparative audit of those sites.

## 10. Final recommendation

Atlas should communicate its identity as a deterministic deployment orchestrator with bounded AI-assisted repair, rather than merely another AI coding tool. Focus first on self-healing, configuration, security, reproducible tutorials and accurate support claims. Expand the documentation incrementally, keeping the existing visual design and avoiding unnecessary page proliferation.

The target is not simply more documentation: it is documentation that lets a developer predict Atlas's behavior, understand its boundaries, recover from failure and contribute confidently.

**Limitations:** This report consolidates the preceding public documentation review. The current Go implementation, exact configuration schemas, command registrations and runtime guarantees have not been independently verified here. Diagrams, scores, page inventory and sample payloads are proposed editorial material. No repository or website changes have been made.
