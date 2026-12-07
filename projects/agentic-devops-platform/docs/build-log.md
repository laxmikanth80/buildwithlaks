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
| Repos | `buildwithlaks-infra` (all Terraform/Terragrunt + Ansible) and `buildwithlaks` (apps, agents, site content, K8s manifests, docs) | Infra isolated with its own CI and permissions; app repo never holds cloud-wide changes |
| Terragrunt layout | One `root.hcl` per project + shared `common.hcl` + an `account/` folder for account-wide resources | Each project builds and destroys on its own; things that exist only once per account (GitHub OIDC provider, hosted zone) live in `account/`, which is never destroyed |
| Hosted zone | Import the existing zone into Terraform (`account/`) with `prevent_destroy` | Learn `terraform import`; deleting the zone would change the name servers and take the domain offline |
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

### 2026-12-06: Design decisions ✅
- **Two repos:** `buildwithlaks-infra` holds all Terraform/Terragrunt (+ Ansible for EC2 config if needed). `buildwithlaks` keeps site content, apps, agents, K8s/Argo CD manifests and docs. The site workflow in `buildwithlaks` deploys with an OIDC role that `buildwithlaks-infra` creates.
- **One `root.hcl` per project** so each project builds and destroys on its own (own VPC, own state prefix). Shared values (region, state bucket, domain, tags) sit once in `common.hcl`.
- **`account/` folder** for things that exist only once per AWS account and that every project uses: GitHub OIDC provider, Route 53 hosted zone, domain-wide DNS records (CAA, SPF, DMARC). Built once, never destroyed.
- **Hosted zone is imported** into Terraform (learning `terraform import`), protected with `prevent_destroy`.
- **Lifecycle tiers:** always on (`account/`, `portfolio/`) · project lifetime (VPC, ECR) · per session (EKS, fck-nat).
- **No account ID in Git:** state bucket name is built with `get_aws_account_id()` at run time.

### Plan
| # | Step | Result |
|---|---|---|
| 1 | Tools: Terraform 1.17.3 (tfenv), Terragrunt 1.2.4 ✅ | |
| 2 | App repo `buildwithlaks` ✅ | |
| 3 | Create `buildwithlaks-infra`; move infra folders out of `buildwithlaks`; group projects under `projects/` ✅ | Infra isolated |
| 4 | `common.hcl` + `account/root.hcl` (S3 state, `use_lockfile = true`, generated provider) | Terragrunt creates the encrypted, versioned state bucket on first run |
| 5 | `account/live/dns`: **import** the hosted zone; add CAA, SPF `-all`, DMARC `p=reject` | Zone in code; nobody else can issue certs or send mail as the domain |
| 6 | `account/live/github-oidc`: GitHub OIDC provider | One per account, shared by all projects |
| 7 | `projects/portfolio/modules/static-site`: ACM cert, private S3 + CloudFront (OAC), HTTPS redirect, TLS 1.2+, security headers, apex + `www` records | The site's infrastructure |
| 8 | Deploy role for the `buildwithlaks` repo (only this bucket + invalidation) | Push to `main` deploys the site, no keys |
| 9 | First page in `buildwithlaks/projects/portfolio/site/` + GitHub Actions workflow | Site live |
| 10 | Verify | `curl -I`, SSL Labs, securityheaders.com |

**Cost:** about $0.50–1/month.

### Repo layout (changed 2026-12-06: infra in its own repo, projects grouped under `projects/`)
```
buildwithlaks-infra/                 ← all Terraform / Terragrunt / Ansible
├── .terraform-version               ← pins Terraform 1.17.3
├── common.hcl                       ← region, state bucket, domain, default tags
├── account/                         ← shared AWS resources, build once, never destroy
│   ├── root.hcl                     ← state key prefix: account/
│   ├── modules/{dns-zone, github-oidc}
│   └── live/{dns, github-oidc}
├── ansible/                         ← playbooks/roles for EC2 hosts, if needed
├── .github/workflows/               ← terragrunt plan on PR, apply on merge (path filters)
└── projects/                        ← one folder per project, each with its own root.hcl
    ├── portfolio/                   ← always on
    │   ├── root.hcl                 ← state key prefix: portfolio/
    │   ├── modules/static-site/
    │   └── live/prod/site/
    ├── agentic-devops-platform/     ← Project 1
    │   ├── root.hcl                 ← state key prefix: agentic-devops-platform/
    │   ├── modules/
    │   └── live/{core, eks}/        ← core = project lifetime, eks = per session
    └── distilled-ops-model/  failure-prediction-mlops/   ← same pattern later

buildwithlaks/                       ← app repo (same project paths as the infra repo)
├── projects/
│   ├── portfolio/site/              ← website files
│   └── agentic-devops-platform/{docs, platform, apps, agents}
└── .github/workflows/               ← build/test/deploy apps and site
```
**State key prefix is written by hand** in each `root.hcl` (e.g. `key = "portfolio/${path_relative_to_include()}/terraform.tfstate"`), not taken from the full folder path. Renaming or moving folders later then never "loses" the state.

Destroy commands (Terragrunt 1.x):
- End of session: `cd projects/agentic-devops-platform/live/eks && terragrunt run --all destroy`
- Finished with Project 1: same command from `projects/agentic-devops-platform/live`

---

## 5. Concepts added from my AI-agents course
_(none yet)_

## 6. Useful commands
```bash
aws sso login
aws sts get-caller-identity
aws route53 list-hosted-zones
terraform init / plan / apply / destroy
cd projects/portfolio/live/prod/site && terragrunt plan / apply   # Terragrunt runs Terraform for you
tfenv list / tfenv install latest / tfenv use <ver>
```

**Terraform vs Terragrunt:** modules are the recipes (how to build); Terragrunt is the kitchen manager (which recipe, in which account, with which inputs, and where the state is filed).
