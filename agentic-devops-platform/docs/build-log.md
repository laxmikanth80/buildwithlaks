# Project 1: agentic-devops-platform (AI-Powered Internal Developer Platform)

Running notes for everything we decide and build. Newest work is at the bottom of the **Build log**.
Blueprint (visual): https://claude.ai/artifact/7dFt29EdHKATNAJShRU6Wa

> This file lives in a public repo. Never put secrets, access keys, account IDs or personal emails here.

---

## 1. What we are building

A production-style platform where **AI agents plan changes and open pull requests, a human approves, and Argo CD applies them.**

| App | What | URL |
|---|---|---|
| App 1: **Pulse** | Status page. FastAPI `web`, `api`, `checker` + Postgres. Probes every service. | status.buildwithlaks.com |
| App 2: **OpsPilot** | Multi-agent platform (LangGraph). Web UI where you type a request and watch agents work. | opspilot.buildwithlaks.com |
| Portfolio site | Static site, always on | buildwithlaks.com |

**Core rule:** agents never change the cluster directly. Agent → Git PR → human approves → CI → Argo CD syncs → agent verifies.

## 2. Decisions

| Topic | Decision | Why |
|---|---|---|
| Domain | `buildwithlaks.com` (Route 53) | Personal brand; DNS, certs, ExternalDNS in one place |
| Region | `us-east-1` | Cheapest, and CloudFront certificates must be here |
| Budget | $50/month hard cap | Run EKS in sessions; see cost tricks below |
| Agent framework | LangGraph | Most used for production multi-agent flows |
| CI | GitHub Actions + OIDC | Current standard; no stored AWS keys (replaces Jenkins) |
| CD | Argo CD + Argo Rollouts | GitOps standard, safe canaries |
| Mesh + ingress | Istio ambient + Gateway API | ingress-nginx is retired; one tool for both |
| IaC tooling | Terraform modules + **Terragrunt** for live config | DRY state/provider config across site, lab, EKS and customer-demo environments; auto-creates the S3 state bucket |
| Order | Phase A on Multipass, then Phase B on EKS | Free development, pay only for the final version |
| Career framing | Also aiming at Forward Deployed Engineer roles | Write each project as a customer case study |

### Full stack
- **Infra:** Terraform + Terragrunt, EKS, Karpenter, Pod Identity, ECR (GHCR in Phase A)
- **Supply chain:** Trivy, Syft, Cosign, Kyverno
- **Delivery:** GitHub Actions, Argo CD (app of apps), Argo Rollouts, Kustomize overlays, Helm, Renovate
- **Network/security:** Istio ambient, Gateway API, cert-manager (Let's Encrypt DNS-01), ExternalDNS, External Secrets (SSM Parameter Store)
- **Observability:** OpenTelemetry Collector, Prometheus, Loki, Tempo, Grafana, OpenCost, Chaos Mesh
- **AI:** LangGraph, MCP servers (K8s, Argo CD, GitHub, Prometheus), LiteLLM, Postgres + pgvector, Langfuse, promptfoo

### Build layers
1. Foundation: Multipass cluster (Phase A) / Terraform EKS (Phase B)
2. CI: GitHub Actions → scan, SBOM, sign → registry
3. GitOps CD: Argo CD + Rollouts
4. Production-ready: Istio, TLS, secrets, policy, observability, public domain
5. Tools for AI: MCP servers, LiteLLM, Langfuse
6. Multi-agent: OpsPilot, memory, evals, Chaos Mesh demos

### Phase A vs Phase B
| Need | Phase A: Multipass ($0) | Phase B: EKS |
|---|---|---|
| Cluster | New `p1-cp` (2 CPU/4 GB), `p1-w1`, `p1-w2` (4 CPU/12 GB/60 GB). CKA cluster untouched. | Terraform EKS, Karpenter spot |
| Registry | GHCR | ECR |
| Load balancer | MetalLB | One NLB in front of the Istio gateway |
| TLS | Let's Encrypt DNS-01, `*.lab.buildwithlaks.com` | Let's Encrypt DNS-01, `*.buildwithlaks.com` |
| Secrets | External Secrets, Kubernetes provider | External Secrets, SSM Parameter Store |
| Storage | local-path-provisioner | EBS CSI gp3 |

### Staying under $50
- EKS only in sessions: `terraform apply` to start, `terraform destroy` when done (~40 h/month)
- fck-nat instance instead of a NAT gateway
- SSM Parameter Store instead of Secrets Manager
- One NLB for everything
- LiteLLM spending cap on LLM calls
- Estimate in Phase B: about $24–31/month

---

## 3. Build log

### 2026-12-02: AWS account hardening ✅

**Why:** the CLI was using **root access keys**. MFA protects the console only; access keys bypass it. A leaked root key means full control of the account.

What we did:
1. Enabled **IAM Identity Center** with the **AWS Organizations** option (an "account instance" cannot grant access to AWS accounts).
2. MFA settings: always-on; authenticator apps allowed (Duo); users must register a device at sign-in.
3. Created user `laks`, permission set `AdministratorAccess` (8-hour sessions), and assigned both to the account.
4. Added the SSO profile to `~/.aws/config`:
   ```ini
   [sso-session laks]
   sso_start_url = https://<portal-id>.awsapps.com/start
   sso_region = us-east-1
   sso_registration_scopes = sso:account:access

   [profile laks-admin]
   sso_session = laks
   sso_account_id = <account-id>
   sso_role_name = AdministratorAccess
   region = us-east-1
   output = json
   ```
5. Deleted the **root access key** (root → Security credentials → Access keys) and the old IAM user `platform-foundation-admin`.
6. Emptied `~/.aws/credentials`; added `export AWS_PROFILE=laks-admin` to `~/.zshrc`.

Daily use:
```bash
aws sso login                # browser + Duo, once a day
aws sts get-caller-identity  # should show assumed-role/AWSReservedSSO_AdministratorAccess_.../laks
```

**Gotcha we hit:** `aws sso login` failed with *"Missing … sso_start_url, sso_region"* in a terminal opened before `~/.zshrc` changed, so it used `[default]`. Fix: `source ~/.zshrc` or open a new terminal.

### 2026-12-02: Domain ✅
- Registered `buildwithlaks.com` in **Route 53 → Registered domains** (auto-renew, transfer lock, privacy protection on).
- Route 53 created the hosted zone automatically.
- Check status: `aws route53domains list-operations --region us-east-1`
- To do: click the contact verification email if it arrived (otherwise suspended after 15 days).

### 2026-12-02: Budget ✅
Budget `monthly-50` with email alerts: actual 50% ($25), 80% ($40), 100% ($50), and forecast 100%.
```bash
aws budgets create-budget --account-id <account-id> \
  --budget file://budget.json \
  --notifications-with-subscribers file://notifs.json
```
- Budgets only alert; they do not stop resources.
- Billing data can lag up to ~24 hours.
- Later: move this into Terraform.

### 2026-12-04: Repo setup gotchas
- **Wrong folder:** folders were first created in `~/CKA` because the shell was still there. Habit: run `pwd` (or glance at the prompt) before `mkdir`, `git init`, `terraform`, `rm`.
- **Empty `.terraform-version`:** `terraform version ... > .terraform-version` fails, because the shell creates the empty file *before* terraform runs, and tfenv then reads that empty file ("Version could not be resolved"). Fix:
  ```bash
  rm .terraform-version
  tfenv version-name > /tmp/tfver && mv /tmp/tfver .terraform-version
  ```
  Lesson: a `.terraform-version` file in a folder overrides tfenv's default version.
- **`gh repo create` with no options** opens an interactive wizard. Use the full command with `--public --source=. --remote=origin --push` (the same as "Push an existing local repository").

### 2026-12-04: Steps 1–2 done ✅ (tools + repo)
- Terraform upgraded with tfenv to **1.17.3**, pinned in `.terraform-version`.
- Terragrunt **1.2.4** installed with Homebrew.
- Repo created and pushed: https://github.com/laxmikanth80/buildwithlaks (11 files, first commit).
- zsh: added `setopt interactivecomments` so pasted commands with `# comments` work.
- Tip: paste one `cat > file <<'EOF' … EOF` block at a time; if you see `heredoc>`, the closing `EOF` line was missed.

---

## 4. Current step: repo + https://buildwithlaks.com

### Customer brief (FDE exercise)
> **Customer:** Laks, a platform engineer building a public portfolio.
> **Problem:** projects need a professional, always-on home that recruiters can open from anywhere.
> **Constraints:** under $2/month; HTTPS only; no servers to patch; everything in code; deploys without stored cloud keys.
> **Success:** `https://buildwithlaks.com` loads over HTTPS with an A+ security header grade, `http://` and `www` redirect, and a push to `main` updates the site within 2 minutes.

### Plan
| # | Step | Result |
|---|---|---|
| 1 | Upgrade Terraform (via **tfenv**) to the latest release; install **Terragrunt** | Needed for S3 native state locking; Terragrunt for DRY environments |
| 2 | Create GitHub repo `buildwithlaks` (monorepo) | `infra/ platform/ apps/ agents/ site/ docs/` |
| 3 | `root.hcl` (repo root): Terragrunt remote state in S3 (`use_lockfile = true`) + generated AWS provider | Terragrunt creates the versioned, encrypted state bucket on first run; no bootstrap module, no DynamoDB |
| 4 | `portfolio/infra/modules/static-site`: ACM certificate (DNS validation) | Free certificate that auto-renews |
| 5 | Private S3 bucket + CloudFront with Origin Access Control | Bucket never public; only CloudFront can read it |
| 6 | CloudFront: HTTP→HTTPS redirect, TLS 1.2+, security headers (HSTS) | HTTPS enforced even though `.com` doesn't force it |
| 7 | Route 53: A/AAAA alias for apex and `www`; `www` → apex redirect | Clean single address |
| 8 | DNS hardening: CAA (Amazon + Let's Encrypt only), SPF `-all`, DMARC `p=reject` | Nobody else can issue certs or send mail as you |
| 9 | First page in `site/` | Simple HTML now; Astro later |
| 10 | GitHub Actions + OIDC role (only this bucket + invalidation) | Push to `main` → site deploys, no keys |
| 11 | Verify | `curl -I`, SSL Labs, securityheaders.com |

**Cost:** about $0.50–1/month (hosted zone already counted; S3 pennies; CloudFront and ACM free at this size).

### Repo layout (changed 2026-12-04: one folder per project)
```
buildwithlaks/                       ← umbrella repo, one folder per project
├── README.md                        ← portfolio index linking all projects
├── root.hcl                         ← Terragrunt: shared S3 state + AWS provider for ALL projects
├── .terraform-version  .gitignore
├── .github/workflows/               ← GitHub only reads workflows here; path filters per project
├── portfolio/                       ← buildwithlaks.com (shared showcase)
│   ├── site/                        ← website files
│   └── infra/
│       ├── modules/static-site/     ← Terraform "recipe": S3, CloudFront, ACM, Route 53
│       └── live/prod/site/          ← Terragrunt: "build static-site for buildwithlaks.com"
├── agentic-devops-platform/                ← Project 1 (this build log)
│   ├── docs/build-log.md
│   ├── infra/modules/  infra/live/  ← EKS, lab DNS IAM, customer-demo account
│   ├── platform/                    ← Argo CD app of apps
│   ├── apps/                        ← pulse/, opspilot/
│   └── agents/                      ← LangGraph + MCP servers
├── distilled-ops-model/             ← Project 2 (later)
└── failure-prediction-mlops/        ← Project 3 (later)
```
Folder link on GitHub: `https://github.com/laxmikanth80/buildwithlaks/tree/main/agentic-devops-platform`

---

## 5. Concepts added from my AI-agents course
_(none yet)_

## 6. Useful commands
```bash
aws sso login
aws sts get-caller-identity
aws route53 list-hosted-zones
terraform init / plan / apply / destroy
cd portfolio/infra/live/prod/site && terragrunt plan / apply   # Terragrunt runs Terraform for you
tfenv list / tfenv install latest / tfenv use <ver>
```

**Terraform vs Terragrunt:** modules are the recipes (how to build); Terragrunt is the kitchen manager (which recipe, in which account, with which inputs, and where the state is filed).
