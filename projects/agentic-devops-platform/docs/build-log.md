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

### 2026-12-06: Step 4 done ✅ (Terragrunt wiring + state bucket)
- `common.hcl` (repo root): region, domain, state bucket `buildwithlaks-tfstate-<account-id>` (ID looked up with `get_aws_account_id()`), default tags.
- `account/root.hcl`: S3 remote state (key `account/<unit path>/terraform.tfstate`, `encrypt`, `use_lockfile`) and a generated AWS provider with default tags + `Project = account`.
- First unit `account/live/dns/terragrunt.hcl` only includes the root config.
- `terragrunt render` shows the merged config; `terragrunt backend bootstrap` created the bucket (Terragrunt 1.x no longer creates it silently during `init`).
- Verified: versioning Enabled, all 4 public-access blocks true, encryption `aws:kms`.
- Terragrunt-generated `backend.tf` / `provider.tf` are never committed; they're rebuilt each run.

### 2026-12-06: Step 5 done ✅ (hosted zone imported)
- Module `account/modules/dns-zone`: `aws_route53_zone` with `prevent_destroy`, plus CAA (`amazon.com`, `letsencrypt.org`), apex TXT `v=spf1 -all`, `_dmarc` TXT `p=reject`. AWS provider pinned `~> 6.75`.
- Unit `account/live/dns`: Terragrunt `generate "import"` writes an `import { to = aws_route53_zone.this, id = "<zone-id>" }` block into the root module. Plan showed **1 to import, 3 to add, 0 to change, 0 to destroy**.
- **Import = adopting, not creating.** Without it Terraform would create a second zone with different name servers, and the domain would keep pointing at the old one.
- `import` block (Terraform 1.5+) vs `terraform import` command: the block shows up in `plan` and can be reviewed in a PR; the command writes to state immediately with no preview.
- `zone_comment` was set to the existing comment ("HostedZone created by Route53 Registrar") so the first plan showed a pure import with no changes.
- Verified: one zone only, registrar name servers == zone name servers, tags applied, records answer from Route 53 and public resolvers.
- **Gotcha:** an empty `dig` answer right after apply can be negative caching (a resolver remembers "no record" for up to the SOA TTL, 900 s here). Ask the authoritative server directly: `dig TXT buildwithlaks.com @ns-200.awsdns-25.com`.
- `.terraform.lock.hcl` is committed (pins the exact provider build for CI).

- Removed the one-time import block, then `rm -rf .terragrunt-cache` (removing a `generate` block does not delete a file it already wrote into the cache). `plan` → **No changes**.
- `plan -destroy` → **Error: Instance cannot be destroyed** — `prevent_destroy` stops the *whole* plan, so the records were not deleted either. Limits: it only guards against destroy via Terraform, and deleting the resource block from code removes the guard with it — that's what PR review is for.
- `tags = {}` but `tags_all` has 4 tags: `tags` = set on the resource itself, `tags_all` = resource tags + provider `default_tags`.

### 2026-12-06: Existing GitHub role left as-is
- Found an older IAM role (March 2026, not in Terraform) that lets the `main` branch of my `aws-mlops-platform` repo use one DVC S3 bucket. It trusts the GitHub OIDC provider, which no longer existed.
- Decision: **leave it as-is**. Our projects get their own new roles (step 8).
- Side effect to remember: once step 6 creates the provider, that old role works again, because the provider ARN is the same (it is built from the URL). Its access is limited to that one bucket.

### 2026-12-06: Step 6 done ✅ (GitHub OIDC provider)
- Module `account/modules/github-oidc`: `aws_iam_openid_connect_provider` with url `https://token.actions.githubusercontent.com` and audience `sts.amazonaws.com`. No thumbprint in code; AWS filled one in itself, and it isn't used to check GitHub tokens anymore.
- State: `account/live/github-oidc/terraform.tfstate`. `terragrunt run --all plan` from `account/` plans both units.
- **How OIDC works (conference badge analogy):** GitHub signs a short-lived token (JWT) for each job → the job calls STS `AssumeRoleWithWebIdentity` → STS checks the provider exists for the token's `iss`, the signature is GitHub's, `aud` = `sts.amazonaws.com`, and the role's trust policy allows the `sub` → it returns 1-hour credentials. No AWS keys stored in GitHub.
- **The rule that matters:** the provider trusts *all* of GitHub. Every role must pin `sub`, e.g. `repo:laxmikanth80/buildwithlaks:ref:refs/heads/main`. A role with no `sub` condition can be used by any GitHub repo in the world.
- The workflow needs `permissions: id-token: write`; then `aws-actions/configure-aws-credentials` with `role-to-assume`.
- Same idea as EKS IRSA (cluster OIDC issuer → IAM role for a pod).

### 2026-12-07: Step 7a–7b done ✅ (portfolio root.hcl + ACM certificate)
- `projects/portfolio/root.hcl`: same as `account/root.hcl` with `project = "portfolio"` → state `portfolio/live/prod/site/terraform.tfstate`, tag `Project = portfolio`. Duplication is deliberate (each project self-contained); shared values come from `common.hcl`.
- Module `projects/portfolio/modules/static-site`, one file per service: `dns.tf` (zone **looked up** with a `data` source, never managed here), `acm.tf` (certificate for apex + `www`, DNS validation records via `for_each`, `aws_acm_certificate_validation` wait step, `create_before_destroy`).
- Certificate **ISSUED** for `buildwithlaks.com` + `www.buildwithlaks.com`. The two `_<hash>` CNAME records must stay: ACM uses them to auto-renew.
- `RenewalEligibility: INELIGIBLE` is normal until the certificate is attached to CloudFront (ACM only renews certificates that are in use).
- `data` vs `resource`: `resource` = Terraform creates and owns it; `data` = read-only lookup. A portfolio destroy can never touch the zone.

### 2026-12-07: Step 7c done ✅ (private S3 + CloudFront)
- `s3.tf`: bucket `buildwithlaks-com-site-<account-id>` (dashes, not dots), all 4 public-access blocks, `BucketOwnerEnforced` (ACLs off), SSE-S3 (AES256, so CloudFront needs no KMS permission), `force_destroy` (files rebuilt from Git). Bucket policy: `s3:GetObject` only for `cloudfront.amazonaws.com` **with `AWS:SourceArn` = this distribution**, plus deny non-HTTPS.
- `cloudfront.tf`: Origin Access Control (SigV4 signing; replaces legacy OAI), aliases apex + `www`, managed `CachingOptimized` policy, `redirect-to-https`, HTTP/2+3, IPv6, `PriceClass_100`, TLS 1.2+ `sni-only` with the ACM certificate, 403 → `/404.html` (404 status).
- Outputs for later steps: bucket name/ARN, distribution ID/ARN/domain, CloudFront hosted zone ID.
- Gotcha: `InvalidGrantException ... get_aws_account_id` = SSO session expired (8 h). Run `aws sso login`; helper `awsok` in `~/.zshrc`.
- Verified with a test `index.html`: through CloudFront **200** (`x-cache: Hit from cloudfront` on the 2nd request); `http://` → **301** to `https://`; direct bucket URL → **403**; missing page → 403 for now (no `/404.html` yet, comes in step 9).

### 2026-12-07: Step 7d done ✅ (security headers + viewer-request function)
- `headers.tf`: response headers policy — HSTS 1 year + `includeSubDomains` (no `preload` yet: hard to undo), CSP from variable `content_security_policy` (default `'self'` only), `X-Frame-Options: DENY`, `nosniff`, `strict-origin-when-cross-origin`, `X-XSS-Protection: 0`, custom `Permissions-Policy`.
- CloudFront Function `functions/viewer-request.js` (cloudfront-js-2.0, viewer-request): `www.` → 301 to apex keeping path + query; `/path/` and `/path` → `/path/index.html` (needed because the private S3 REST origin has no "index document" feature).
- Neither the function nor the headers policy touches S3 — the bucket policy (7c) is unchanged; only the distribution reads S3 via OAC. Order per request: function → cache → S3 (OAC) → headers policy → browser.
- Tested before DNS with `curl --resolve <host>:443:<cloudfront-ip>`: all 7 headers present; `www` → 301 `https://buildwithlaks.com/about?...` (query order may change, harmless); `/test/` and `/test` both serve `/test/index.html`; `http://` → 301 https.

### 2026-12-07: Step 7e done ✅ — https://buildwithlaks.com is live
- `dns.tf`: Route 53 **alias** A + AAAA records for apex and `www` → CloudFront (`for_each` over `toset([domain, "www.domain"])`). Records live in the account's zone but are owned by the portfolio state; destroying portfolio removes only these 4 records.
- Why alias, not CNAME: the apex can't be a CNAME (it must hold NS/SOA); alias looks like plain A/AAAA to the internet, follows CloudFront's changing IPs, no extra lookup, free queries. `alias.zone_id` = CloudFront's global zone, taken from the distribution output.
- Verified: A and AAAA resolve publicly; `https://buildwithlaks.com` → 200 with all security headers, IPv6 works; `www` → 301 apex; `http` → 301 https; certificate CN=buildwithlaks.com issued by Amazon, valid to Jun 2027 (auto-renews).
- **Lesson — edge cache:** after `aws s3 rm` of `/test/index.html`, CloudFront still served it (`x-cache: Hit from cloudfront`, `age: 672`). Deleting from S3 doesn't clear edge copies; they live until the TTL (up to 24 h with CachingOptimized) or an invalidation: `aws cloudfront create-invalidation --distribution-id <id> --paths "/test/*"`. The deploy workflow (step 9) will invalidate after each sync.

### 2026-12-08: Step 8 done ✅ (GitHub deploy role)
- Module `projects/portfolio/modules/github-deploy-role`, unit `projects/portfolio/live/prod/deploy-role` → role `portfolio-site-deploy`.
- **Trust policy (who):** federated OIDC provider (looked up with a `data` source by URL), `aud = sts.amazonaws.com`, `sub = repo:laxmikanth80/buildwithlaks:ref:refs/heads/main` with **StringEquals** (no wildcards). Max session 1 h.
- **Permission policy (what), inline:** `s3:ListBucket` on the bucket ARN; `s3:PutObject` + `s3:DeleteObject` on `bucket/*`; `cloudfront:CreateInvalidation` + `GetInvalidation` on the one distribution. No `GetObject` (sync compares by listing).
- Values from other units: shared `account/` resources → `data` lookup (no coupling); same-project `site` outputs → Terragrunt **`dependency`** block (also sets order: site before deploy-role). `mock_outputs` only for init/validate/plan on a fresh setup.
- Verified with `aws iam simulate-principal-policy`: Put/Delete on site objects **allowed**, ListBucket and invalidation **allowed**; GetObject on the site, anything on the state bucket, `ec2:RunInstances`, `iam:CreateUser` → **implicitDeny** (nothing allows it = denied).
- Gotcha: a GitHub `environment:` in the job changes the token `sub` to `repo:…:environment:<name>`; the trust policy would then need updating.
- zsh gotchas: `$VAR:role` is read as a zsh modifier (`:r`) — write `${VAR}:role`; zsh doesn't split unquoted `$1` into words like bash.

### 2026-12-09: Step 9 done ✅ — site deployed by GitHub Actions over OIDC
- `buildwithlaks/projects/portfolio/site/`: `index.html`, `404.html`, `css/site.css`, `favicon.svg`. No inline `<style>`/`style=""`/`<script>` because our CSP only allows files from our own domain.
- `.github/workflows/deploy-site.yml`: on push to `main` (path filter on the site + workflow), `permissions: id-token: write`, `concurrency`, `actions/checkout@v7`, `aws-actions/configure-aws-credentials@v6` → `aws s3 sync --delete` → `create-invalidation /*`.
- Repo settings: secrets `AWS_DEPLOY_ROLE_ARN`, `SITE_BUCKET` (contain the account ID → masked in public logs); variable `CF_DISTRIBUTION_ID`. UI: repo → Settings → Secrets and variables → Actions.
- Result: title served, `/nope` → **404** (custom page), CSS and favicon served with the right content types, old `/test/` gone (sync `--delete` + invalidation).

**Failure 1: `Not authorized to perform sts:AssumeRoleWithWebIdentity`**
- Cause: GitHub's **immutable OIDC subject** is on for this repo (`use_immutable_subject: true`). The token's `sub` is `repo:laxmikanth80@40916813/buildwithlaks@1483691063:ref:refs/heads/main` (owner/repo numeric IDs), not `repo:laxmikanth80/buildwithlaks:ref:refs/heads/main`.
- Why GitHub does it: names can be re-registered after a rename/delete; numeric IDs are never reused → a look-alike repo can't match.
- Fix: module input `github_repo_subject = "laxmikanth80@40916813/buildwithlaks@1483691063"`, trust `sub = repo:<subject>:ref:refs/heads/main`. Plan was 1 in-place change. Then `gh run rerun <id>`.
- Find the prefix: `gh api repos/<owner>/<repo>/actions/oidc/customization/sub --jq .sub_claim_prefix` (no page in the web UI).

### OIDC troubleshooting runbook
1. **Which step failed?** The credentials step = *trust* problem (who). A later step with `AccessDenied` = *permission* problem (what).
2. **Read the error text:**
   | Error | Usual cause |
   |---|---|
   | `Not authorized to perform sts:AssumeRoleWithWebIdentity` | `sub`/`aud` don't match the trust policy, or wrong role ARN in the secret |
   | `Could not load credentials` / `ACTIONS_ID_TOKEN_REQUEST_URL` missing | workflow lacks `permissions: id-token: write` |
   | `No OpenIDConnect provider found` | provider missing in the account (step 6) |
   | `Incorrect token audience` | `aud` not in the provider's `client_id_list` |
   | `AccessDenied` on s3/cloudfront | permission policy (bucket vs `bucket/*`, wrong ARN) |
3. **Compare both sides of the trust check:**
   - AWS side: `aws iam get-role --role-name <role> --query Role.AssumeRolePolicyDocument`
   - GitHub side: `gh api repos/<owner>/<repo>/actions/oidc/customization/sub`, or print the real token claims in a debug step (below).
4. **CloudTrail** → Event history → event name `AssumeRoleWithWebIdentity` shows failed attempts and the error code.
5. Logs: `gh run view <id> --log-failed`; re-run: `gh run rerun <id>`.

Debug step that prints the token's claims (not the token itself) — add temporarily, remove after:
```yaml
- name: Debug OIDC claims
  run: |
    curl -sH "Authorization: bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \
      "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=sts.amazonaws.com" \
      | jq -r .value \
      | jq -R 'split(".")[1] | gsub("-";"+") | gsub("_";"/") | @base64d | fromjson | {sub, aud, repository, ref, environment}'
```

### 2026-12-09: Step 10 done ✅ — buildwithlaks.com complete
- Grades: **SSL Labs A+**, **securityheaders.com A+**, **Mozilla Observatory A+** (recorded in the `buildwithlaks-infra` README).
- Terminal checks: TLS 1.1 refused; TLS 1.2 and 1.3 accepted (`openssl s_client -tls1_3`); HTTP/3 advertised (`alt-svc: h3`).
- Gotcha: macOS's built-in curl (SecureTransport/LibreSSL) can't force TLS 1.3 with `--tlsv1.3`, so it reports a failure. Use `openssl s_client -tls1_3` instead.
- Cost allocation tags `Project` and `ManagedBy` **activated** (Billing → Cost allocation tags; new console = one list with a search box, user tags show as Type "Resource"). Cost Explorer → Group by → Tag → Project after ~24 h. "Backfill tags" can apply them to earlier months.
- Not done (optional later): DNSSEC (Route 53 + KMS key, ~$1/month).

**Decision: secrets tooling.** Keep GitHub secrets/variables for the deploy config (it is configuration, not credentials — OIDC removed the credentials). Later: have Terraform's GitHub provider write them when infra CI is added. **Vault/OpenBao** is a candidate for P1 Phase A on Multipass for *dynamic database credentials* (Pulse/Postgres), where it solves a real problem; not on EKS-only, because the cluster runs in sessions.

### 2026-12-09 → 12-10: Infra CI for `buildwithlaks-infra` (CI-1 … CI-5) ✅
Flow: **branch → PR → plan comment → review → merge → infra-apply waits → I approve → apply.** No laptop credentials in the loop.

- **CI-1: two OIDC roles** (`account/live/github-infra-ci`).
  - `infra-ci-plan`: ReadOnlyAccess + write `*.tflock` only + deny SSM/Secrets Manager reads; trusts `sub = repo:<immutable>:pull_request`.
  - `infra-ci-apply`: AdministratorAccess; trusts only `sub = repo:<immutable>:environment:production`.
  - Why two: `terraform plan` runs *unreviewed* PR code (providers, `external` data source…), so PRs only ever get read-only.
- **CI-2: GitHub gates** (done with `gh api`, no files).
  - Environment `production`: required reviewer = me, self-review allowed (solo), deployment branches = `main` only.
  - `AWS_PLAN_ROLE_ARN` = repo secret; `AWS_APPLY_ROLE_ARN` = *environment* secret (only visible after approval).
  - Ruleset `protect-main`: PR required (0 approvals), no force-push, no delete.
  - Fork PR workflows need approval for all outside contributors.
- **CI-3: `infra-plan.yml` + `.github/scripts/plan.sh`** on every PR.
  - Plans only the areas the PR touched (`account/`, `projects/<name>/`); `common.hcl` / `.terraform-version` / `.github/` → everything.
  - One PR comment, updated in place (hidden `<!-- infra-plan -->` marker): `+add ~change -destroy` table + collapsible plan per unit.
  - Account ID masked in logs and replaced with `<ACCOUNT_ID>` in the comment (public repo).
  - Plan JSON stays on the runner for CI-6 — **not** an artifact: `show -json` contains sensitive values in clear text, and public-repo artifacts are downloadable.
- **CI-4: `infra-apply.yml` + `apply.sh`** on push to `main` (paths: `account/**`, `projects/**`, `common.hcl`, `.terraform-version`).
  - `environment: production` → waits for approval; `terragrunt run --all apply` per changed area (respects dependency order); `concurrency` with no cancel.
  - Shared pieces so plan and apply can't drift: composite action `.github/actions/setup-iac-tools` (Terraform from `.terraform-version`, Terragrunt 1.2.4 checksum-verified) and `changed-areas.sh`.
  - Correction to my mental model: environment approval gates the **job start**; a job can't pause midway. So what I approve is the **PR plan**, and the apply job re-plans + `-auto-approve`.
- **CI-5: end-to-end test + lock-down.**
  - Ruleset now requires check `plan` (from GitHub Actions, app id 15368) and **branch up to date** before merge → the PR plan always matches what lands on main.
  - Test: zone comment change → plan `~1` → merge → approved → `Apply complete! 0 added, 1 changed, 0 destroyed`. Verified in Route 53.
- **CI-6 (2026-12-11 → 12-12): AI plan review v1 + post-apply verification.**
  - **Model: Amazon Nova Micro on Bedrock** (`amazon.nova-micro-v1:0`), called with the model-agnostic **Converse API** (`boto3`). Chosen for cost (~$0.001/review: 1,490 in / 88 out tokens on the first real run). Upgrade = add the model ID to `ai_review_model_ids` (IAM) + change `AI_REVIEW_MODEL` (workflow).
  - **No API key:** the plan job's OIDC credentials call Bedrock. `infra-ci-plan` got an inline policy allowing only `bedrock:InvokeModel` on `arn:aws:bedrock:us-east-1::foundation-model/amazon.nova-micro-v1:0` (foundation-model ARNs have no account ID). Shipped as a Terraform PR through the pipeline itself.
  - `ai_review.py`: plan JSON → keep only changed resources → mask Terraform-sensitive values → Converse with a forced `submit_review` tool (structured output) and `temperature: 0` → second PR comment (`<!-- ai-plan-review -->`). Advisory: `continue-on-error`, never a required check; errors show only the error code (raw AWS messages can contain ARNs).
  - `verify.sh` after apply: re-plan each applied unit with `-detailed-exitcode` (0 = AWS matches code, 2 = drift) + smoke test of the site (200 / 301 / 301, with retries) when portfolio is applied. Results go to the run **Summary** page.
  - CI-6d: `apply-comment.sh` posts **✅ Applied and verified** (or ❌) on the merged PR. A push event has no PR number, so it looks it up: `gh api repos/<repo>/commits/<sha>/pulls` (squash commit → PR). Needs `pull-requests: write`.
  - PR #6 shows the full story: plan comment → 🤖 AI review 🟢 low → ✅ applied and verified.
  - Considered and rejected: Anthropic API key (a stored secret), Claude Haiku 5.5 on Bedrock (needs a model-access request; revisit when reviews need more depth).
  - Concepts: `concurrency` (plan: one group per PR, cancel old runs; apply: one repo-wide group, never cancel). Rule: cancel reads freely, never cancel writes.

**Where the approval rule lives:** not in the workflow file. The YAML only says `environment: production`; the rules (reviewers, allowed branches, secrets) are repo settings → Settings → Environments → production. Three things must all line up: the GitHub environment rules, the environment-only secret, and the AWS trust policy on `sub`.

**Gotchas:**
- `terraform plan` writes no file unless `-out=<file>`. The `.tfplan` is binary; read it with `terraform show` (text) / `show -json`. With Terragrunt use an **absolute** path, because Terraform runs inside `.terragrunt-cache/`.
- `terragrunt run --tf-forward-stdout` removes Terragrunt's `STDOUT terraform:` log prefixes (clean plan text for the comment).
- `hashicorp/setup-terraform` needs `terraform_wrapper: false`, or it breaks Terragrunt.
- A required check must run on **every** PR: no `paths:` filter on `infra-plan`, or README-only PRs would wait forever.
- `TG_NO_COLOR=true` (done in CI-6) removes colour codes from the logs.

### 2026-12-21: M1 step 5a-2 done ✅ (session-operator image → ECR)
**Goal:** run the session-operator (5a-1) *inside* EKS. A Pod can only run an image the cluster can pull, and the nodes are Graviton, so we need: a registry (ECR), automated arm64 builds (GitHub Actions), and push permission without AWS keys (OIDC).

```
merge to main (buildwithlaks) ─► session-operator.yml
   verify job (lint, generated files, envtest)
   └► image job: OIDC token ─► STS ─► role adp-image-push ─► ECR login
                 ─► build linux/arm64 ─► push adp/session-operator:<git sha> (+ SBOM, provenance)
PR: image job builds only. No AWS credentials, no push.
```

**A. Infra (`buildwithlaks-infra` PR #19, merged and applied by infra CI)**
- Module `projects/agentic-devops-platform/modules/ecr`, unit `live/core/ecr` (persistent, ~$0.05/month).
  - Why `live/`, not `session/`: the image must exist **before** a session cluster starts; a per-session registry = rebuild everything at every session start.
- `aws_ecr_repository` with `for_each = toset(var.repositories)`. Today one repo, `adp/session-operator`; later Pulse/OpsPilot = one more name in the unit's `repositories` list. Keyed by name, so adding a repo never shifts or recreates the others.
  - Name: `adp` = project prefix (same as `adp-eks`, `adp-eks-secrets`, `adp-image-push`); the `/` is a namespace (ECR has no folders) that groups repos in the console and allows `repository/adp/*` in IAM. One repo = one image name; versions are **tags** inside it.
  - `image_tag_mutability = IMMUTABLE`: a tag can never point to a different image. Tag = git SHA → reproducible deploys, rollback = previous SHA, `latest` never used.
  - `scan_on_push = true` (free basic CVE scan). `encryption_type = KMS` with the AWS-managed `aws/ecr` key: no monthly key fee, Checkov CKV_AWS_136 passes; the `adp-eks-secrets` key stays dedicated to etcd.
  - No `force_delete`: destroy refuses while images exist (safety net for a persistent repo).
- **Lifecycle policy:** rule 1 = untagged images expire after 1 day; rule 2 = keep the newest 15 (`keep_last_images`, validation ≥ 3 so there's always a rollback). ECR rule: the `tagStatus = "any"` rule must have the **highest** `rulePriority`.
  - Images referenced by an image index (arm64 image + attestation manifests are untagged) can't be expired while the index exists, so rule 1 doesn't break them ([AWS docs](https://docs.aws.amazon.com/AmazonECR/latest/userguide/LifecyclePolicies.html)).
- **Push role `adp-image-push`** (same pattern as `portfolio-site-deploy`):
  - Trust: GitHub OIDC provider (looked up with `data`), `aud = sts.amazonaws.com`, `sub = repo:laxmikanth80@40916813/buildwithlaks@1483691063:ref:refs/heads/main` (immutable subject, StringEquals). Max session 1 h.
  - Permissions: `ecr:GetAuthorizationToken` on `*` (AWS has no resource-level control for it); `BatchCheckLayerAvailability`, `InitiateLayerUpload`, `UploadLayerPart`, `CompleteLayerUpload`, `PutImage`, `BatchGetImage`, `GetDownloadUrlForLayer`, `DescribeImages` on the **exact repo ARNs** (from `aws_ecr_repository.this`, so new repos are included automatically). No delete: the lifecycle policy does that.
- Outputs (maps keyed by repo name, never lists): `repository_urls`, `repository_arns`, `push_role_arn`.
- Checks: Checkov 29/29, plan +4 (repo, lifecycle policy, role, role policy). AI review 🟢 low but shallow (4 generic "verify this" notes): Nova Micro didn't analyse the `*` or the trust; another data point for a stronger model later.

**B. GitHub secret** `AWS_ECR_PUSH_ROLE_ARN` (repo-level, app repo), piped so it never shows on screen or in shell history:
`aws iam get-role --role-name adp-image-push --query Role.Arn --output text | gh secret set AWS_ECR_PUSH_ROLE_ARN --repo laxmikanth80/buildwithlaks`

**C. App repo (`buildwithlaks`)**
- `Dockerfile`: `go build -trimpath -ldflags="-s -w"` (dropped `-a`). `-trimpath` = no build-machine paths (reproducible), `-s -w` = no symbol table/DWARF → ~110 MB → ~73 MB uncompressed; **16 MB compressed in ECR**. Already good: multi-stage, `distroless/static:nonroot`, `USER 65532`, `.dockerignore` allow-list.
- `.github/workflows/session-operator.yml`, new `image` job:
  - `needs: verify`, `runs-on: ubuntu-24.04-arm` (native arm64, free for public repos, no QEMU).
  - `permissions: contents: read, id-token: write` on this job only.
  - `env.PUSH = github.event_name == 'push' && github.ref == 'refs/heads/main'` = **lock 1** (AWS steps skipped on PRs). **Lock 2** = the role trusts only `refs/heads/main`, so even a PR that edits the workflow can't push.
  - Steps: checkout → `configure-aws-credentials` (`mask-aws-account-id`) → `amazon-ecr-login` → "Already pushed?" (`describe-images` for the tag: immutable tags reject a 2nd push, so re-runs skip instead of failing) → `setup-buildx` → `build-push-action` (`platforms: linux/arm64`, `provenance: mode=max`, `sbom: true`) → summary with tag + digest.
  - Tag line: `tags: ${{ steps.ecr.outputs.registry || 'local' }}/${{ env.REPOSITORY }}:${{ github.sha }}` = registry (output of the ECR login step) / repo / commit SHA. On a push `github.sha` = the pushed commit (the squash-merge commit); on a PR it's GitHub's temporary test-merge commit, labelled `local/...` and never pushed.
  - **No build cache** (`type=gha`) on purpose: a cache shared with PR runs could poison a published image (zizmor rule). Go build is ~1 min.
  - All actions pinned by SHA. actionlint clean, zizmor: no findings.
- Result: image index tagged `495a582dd0c2914e7a92c55ad5258585cd487472` (= `git rev-parse HEAD` after the merge). `describe-images` shows 3 entries: the **index** (tagged, what we deploy), the arm64 **image** manifest (untagged, 16 MB), and the SBOM/provenance **attestation** (untagged, 0.8 MB). The console shows them as one "Image index".

**Gotchas / lessons**
- Lock files: commit `.terraform.lock.hcl` in **live units** only, never in `modules/` (delete it after a local `terraform init` there).
- After deleting a module's lock file, `terraform validate` says "Missing required provider": just re-run `init`. Validate first, then delete.
- A GitHub `environment:` on the image job would change the token `sub` to `…:environment:<name>` → `Not authorized to perform sts:AssumeRoleWithWebIdentity`. This role trusts the branch, not an environment (unlike `infra-ci-apply`).
- `${{ }}` values go through `env:`, never straight into `run:` (script injection).
- `describe-images` `imageSizeInBytes` is bytes (my first table mislabelled it "MB").
- Console sign-in: the IAM Identity Center access portal (user `laks` + Duo MFA → AdministratorAccess), never the root email.

**Verify any time**
```bash
aws ecr describe-images --repository-name adp/session-operator \
  --query 'imageDetails[].{tags:imageTags,type:imageManifestMediaType,pushed:imagePushedAt,bytes:imageSizeInBytes}' --output table
aws ecr get-lifecycle-policy --repository-name adp/session-operator --query lifecyclePolicyText --output text | jq '.rules[] | {rulePriority, description}'
aws iam get-role --role-name adp-image-push --query 'Role.AssumeRolePolicyDocument.Statement[0].Condition'
gh run list --workflow session-operator.yml -L 3
```

**Later:** bump `actions/checkout` v6.0.2 → v7 in both jobs (one small PR); consider pinning the base images by digest. **Next: 5a-3**, install the operator in EKS at session start, deploying `adp/session-operator@sha256:<digest>`.

### 2026-12-26: M1 step 5a-3, part 1 done ✅ (Helm chart in git → reviewed → published to ECR by CI)
**Goal of 5a-3:** at session start, Terraform installs the session-operator into EKS (chart from ECR, image pinned by digest) and creates the `Session` object. Part 1 (3-0 … 3-2d) = get a reviewed, versioned chart into ECR. Part 2 (3-2e … 3-5) = PR checks, the `session/bootstrap` unit, first real session.

**Design decisions (agreed before writing code)**
1. **Chart stored in ECR as an OCI artifact.** Source stays in git (PR review, history); the *packaged* version goes to ECR. Same registry, IAM, encryption and lifecycle as the images; no extra Helm repo/S3 bucket to run.
2. **Terraform installs the operator** (exception to "Argo CD owns the cluster": Terraform installs only Argo CD and the session-operator, because the operator must exist *before* anything that creates AWS resources, and must be removed *last*).
3. **The `Session` object is a `kubectl_manifest` with `wait = true`**: destroy blocks until the finalizer has drained Ingresses/LoadBalancer Services.
4. **Image pinned by digest** in the unit's inputs, changed only by PR.
5. **Bootstrap unit is validate-only on PR dry-runs** (no cluster exists on PRs).

```
PR (buildwithlaks)  ─► chart job: lint --strict ─► render (digest image) ─► trivy config ─► helm package   (no AWS)
merge to main       ─► same + OIDC ─► role adp-image-push ─► "version already in ECR?" ─► helm push
                       ─► oci://<registry>/adp/charts/session-operator:<Chart.yaml version>
```

**3-0. App repo ruleset `protect-main`** (`buildwithlaks`): no deletion, no force-push, PR required (squash only, review threads resolved), **0 required approvals**. Solo: GitHub never lets an author approve their own PR, so the merge click is the approval. Tested: a direct `git push` to main → `GH013` rejected. Add CODEOWNERS + 1 approval when a second developer joins.

**3-1. Chart generated by kubebuilder** (PR #3): `make build-installer` → `dist/install.yaml` → `kubebuilder edit --plugins=helm/v2-alpha` → `dist/chart/` (21 files).
- Re-running the plugin regenerates `templates/`; `Chart.yaml` is never overwritten and `values.yaml` is preserved, so hand edits live only there.
- `values.yaml`: `manager.image.repository` = placeholder `controller`, **never** the real registry (it contains the account ID). Terraform sets `<registry>/adp/session-operator@sha256:<digest>`; the template appends `:tag` only when the repository has no `@`. `nodeSelector` arm64 + linux.
- `Chart.yaml`: `version` (the chart's own SemVer = the OCI tag) vs `appVersion` (the app inside). Any chart change needs a version bump.
- Removed the generated `test-chart.yml` (GitHub only reads root `.github/workflows`); `dist/install.yaml` git-ignored.
- Tested on kind: pod Running, `Session` Active → deleted, `helm uninstall` kept the CRD (`crd.keep` → `helm.sh/resource-policy: keep`).

**3-2b. Chart repo in ECR** (`buildwithlaks-infra` PR #20): one line in `live/core/ecr`: `repositories = ["session-operator", "charts/session-operator"]`. Plan: 2 add (repo + lifecycle) + 1 in-place change (push role policy now lists both ARNs, shown as "known after apply"). `charts/` keeps chart and image names from ever clashing. First run failed `fmt`: a comment line breaks HCL `=` alignment groups → `terragrunt hcl fmt`.

**3-2c. Pushed a chart by hand first** (throwaway version `0.0.0-learn.1`, deleted afterwards):
- `aws ecr get-login-password | helm registry login --username AWS --password-stdin <registry>`; Helm keeps its **own** login (not Docker's).
- `helm push x.tgz oci://<registry>/adp/charts`: push takes the **parent** path, Helm appends the chart name; pull/show/template take the **full** path + `--version`.
- What ECR stores: an OCI manifest whose config is `application/vnd.cncf.helm.config.v1+json` (Chart.yaml as JSON; that's why the console says "Helm Chart") and one layer `application/vnd.cncf.helm.chart.content.v1.tar+gzip` (the .tgz). No file name: content is addressed by digest; Helm rebuilds `<name>-<version>.tgz` on pull. The pulled .tgz sha256 = the layer digest.
- ECR basic scanning shows `UnsupportedImageError` for charts: expected, a chart has no OS packages. Charts are scanned for misconfiguration in CI (trivy config) and later by Kyverno in the cluster.
- Overwriting the same version → rejected (immutable). Immutable ≠ undeletable: an admin can `batch-delete-image` (CloudTrail records it); the CI role has no delete.
- The failed overwrite still left an **untagged manifest** (helm pushes the manifest, then the tag is refused). Lifecycle rule 1 (untagged > 1 day) cleans it up.

**3-2d. CI `chart` job** (PR #4, merge `cc9391f`): new job in `session-operator.yml`, `needs: verify`, `ubuntu-latest` (a chart is text, any CPU).
- Name + version read from `Chart.yaml` with `yq` (preinstalled on runners), never a `--version` flag: the tag always equals git.
- `helm lint --strict` (warnings fail; `[INFO] icon` is fine).
- Render check: `helm template` with `example.invalid/adp/session-operator@sha256:000…` and `grep -qF 'image: "<ref>"'`; the closing quote proves no `:tag` was appended. (First version used a regex without quotes and would have failed: the template writes the image **quoted**. Always run the check locally once.)
- **Trivy as a pinned binary + sha256** (`sha256sum --check`), not `trivy-action` (its tags were hijacked in 2026). Log line `trivy.tgz: OK`.
- `trivy config --severity HIGH,CRITICAL --exit-code 1 --ignorefile .trivyignore.yaml dist/chart`. One accepted finding, **KSV-0056** "Manage Kubernetes networking" in `manager-role.yaml`: deleting Ingresses/LB Services *is* the operator's job (that's what releases ALBs/NLBs). `.trivyignore.yaml` sits outside `dist/chart` (never packaged), scoped with `paths:` to that one file, with a `statement:` explaining why.
- Push only on main (`PUSH` lock 1 + role trusts main only, lock 2), same role `adp-image-push`, no `amazon-ecr-login` (that one logs in Docker). `set -o pipefail` (GitHub's default shell is `bash -e` **without** pipefail), `::add-mask::` for the account ID, digest read back from ECR = proof the push landed.
- "Already pushed?" prints a **warning**, not a silent pass: same version already in ECR = this change was NOT published (3-2e will block it at PR time).
- `concurrency.cancel-in-progress` now only for PRs: on main, a cancelled run could skip publishing a version for good.
- Review catch: the job-level `env:` block was missing after typing. actionlint/zizmor can't see it (`$VAR` in `run:` is just shell); on main `env.PUSH` would be empty → AWS steps skipped → **green run, nothing published**. Read the diff, not only the linters.
- Result: `adp/charts/session-operator:0.1.0` pushed by CI. Pulled it back: templates/values/CRD byte-identical to git. `Chart.yaml` only *looks* different, because `helm package` re-serializes it (sorted keys, quotes dropped, lines wrapped); compare with `helm show chart` on both sides, not `diff`.

**Verify any time**
```bash
aws ecr describe-images --repository-name adp/charts/session-operator \
  --query 'imageDetails[].{tag:imageTags[0],digest:imageDigest,type:artifactMediaType,pushed:imagePushedAt}' --output table
helm show chart oci://<registry>/adp/charts/session-operator --version 0.1.0
gh run list --workflow session-operator.yml --branch main -L 3
```

**Next (5a-3 part 2):** 3-2e "chart changed → version bumped?" PR check + always-run gate job + required checks in `protect-main`; 3-3 `modules/session-bootstrap` + `session/bootstrap` unit; 3-4 shrink `session-down.sh` to the leak sweep; 3-5 first real session (~$0.40).

### 2026-12-29: M1 step 5a-3e done ✅ (CI that blocks: required `gate`, change detection, chart version-bump check)
**Problem:** CI only *reported*. A red PR could still be merged (no required checks), and a chart change without a version bump would merge fine and then never reach ECR (main only prints "already in ECR"). Making checks required has its own trap: a required check from a workflow with a `paths:` filter never reports on a docs-only PR, so the PR waits forever ("Expected — Waiting for status to be reported").

```
docs-only PR:      changes(operator=false) ─► verify⏭ image⏭ chart⏭ ─► gate ✅  (≈10 s)
operator PR, ok:   changes(true) ─► verify ✅ ─► image ✅ + chart ✅ ─► gate ✅
operator PR, bad:  changes(true) ─► verify ✅ ─► image ✅ + chart ❌ ─► gate ❌  → "Merging is blocked"
```

**PR #6: the gate pattern** (`session-operator.yml`)
- Triggers have **no `paths:`** anymore: the workflow runs on every PR and every push to main, so the required check always reports.
- **`changes` job** (≈5 s, no third-party action): `git diff --name-only <base> HEAD` with `fetch-depth: 0`. Base = `github.event.pull_request.base.sha` on PRs, `github.event.before` on pushes. Output `operator=true` if any path starts with the operator folder or is the workflow file. Base not found → `operator=true` (fail safe: when in doubt, test).
- Only `verify` has `if: needs.changes.outputs.operator == 'true'`. `image`/`chart` need `verify`, and GitHub skips a job automatically when a job it needs was skipped or failed, so one `if:` controls the chain.
- **`gate` job:** `if: always()` + `needs: [changes, verify, image, chart]`, reads `toJSON(needs)` with `jq`.
  - operator changed → every job must be `success`; nothing changed → `success` or `skipped`; `failure`/`cancelled` are never OK.
  - Why `always()`: otherwise gate is *skipped* when verify fails, and a skipped required check counts as **passed**.
  - Why strict when operator changed: verify ❌ → image/chart ⏭. Without the strict rule, "nothing failed among image/chart" would pass.
  - The gate is the aggregator, so it must run last. New jobs only need adding to its `needs:` (in the same reviewed PR); the ruleset never changes.
- **Version-bump step** (PR only, in `chart`, `fetch-depth: 0`): if `git diff --quiet $BASE HEAD -- dist/chart` says the chart changed, the version must be plain `X.Y.Z` and higher than main's (`git show $BASE:./dist/chart/Chart.yaml | yq .version`, compared with `sort -V`, so `0.1.10 > 0.1.9`). No Chart.yaml on main = new chart = OK. It compares with git main, not ECR, so PRs need no AWS access.
- `concurrency.cancel-in-progress` stays PR-only (from 3-2d).

**3-2e-5: `gate` is required.** Ruleset `protect-main` → "Require status checks to pass" → `gate`, source GitHub Actions (`integration_id: 15368`, so only a check posted by Actions counts and nobody can fake a green status through the API). "Require branches to be up to date" **off** (solo: it would force updating every PR after each merge). A check can only be picked once it has reported at least once, which is why this step came last.

**PR #10: the gate explains *why*** (3-2e-6)
- On red, the gate lists the run's failed/cancelled jobs (`gh api …/actions/runs/$GITHUB_RUN_ID/attempts/$GITHUB_RUN_ATTEMPT/jobs`) and repeats their `::error::` annotations (`…/check-runs/<id>/annotations`, minus GitHub's generic "Process completed with exit code 1"). Gate permissions: `actions: read` + `checks: read` (read-only), `GH_TOKEN: ${{ github.token }}`. Best effort: the verdict stays red even if the API call fails.
- Annotation path fix: `::error file=` needs the path **from the repo root**. `git rev-parse --show-prefix` + `dist/chart/Chart.yaml`, plus `line=` of the `version:` line. GitHub shows an annotation inline in "Files changed" only if that file is in the PR's diff; otherwise it's in the Checks tab with a link.

**Tests run on GitHub, on purpose** (stacked draft PRs with `--base <feature branch>`, so the diff holds only the test change and the new workflow is the one that runs):
| Test | Expected | Result |
|---|---|---|
| Real PR #6 (workflow change) | all run, gate 🟢 | ✅ |
| Template changed, version 0.1.0 | chart ❌ "Bump 'version'", gate 🔴 `not OK: chart` | ✅ |
| Same + version 0.1.1 | `version bump OK: 0.1.0 -> 0.1.1`, gate 🟢 | ✅ (closed, nothing published) |
| Docs only | `operator=false`, 3 jobs skipped, gate 🟢 in ≈10 s | ✅ |
| Red PR after the rule | `mergeStateStatus: BLOCKED` | ✅ |
| Gate reasons (PR #11) | `[chart (…)] chart changed but version is 0.1.0…` in the gate | ✅ |

**Gotchas / lessons**
- First docs-only test showed `operator=true`: the test branch was created while still on the previous test branch, so it carried its chart commits. The detection was right. Fix: `git rebase --onto <new base> <old base> <branch>` + `git push --force-with-lease` (fine on a test branch; the ruleset protects main only).
- Closing a PR doesn't delete its branch; `gh pr close --delete-branch` does. `git fetch --prune` removes stale local copies of deleted remote branches.
- On main, a Go-only merge prints "0.1.0 is already in ECR, not published": correct (chart unchanged) but noisy; backlog.
- PR run (`pull_request`) decides **whether** you may merge; main run (`push`) **publishes** after the merge. `gh pr merge --auto --squash` merges by itself once the gate passes (needs repo setting "Allow auto-merge").

**Verify any time**
```bash
gh api repos/laxmikanth80/buildwithlaks/rulesets --jq '.[] | "\(.id) \(.name)"'
gh api repos/laxmikanth80/buildwithlaks/rulesets/<id> --jq '.rules[] | select(.type=="required_status_checks") | .parameters'
gh pr checks <pr>                     # gate must be "pass"
gh pr view <pr> --json mergeStateStatus   # CLEAN = mergeable, BLOCKED = required check not green
```

**Backlog from this step:** fail-fast `precheck` job (version bump, helm lint, trivy ≈15 s before the 4-min envtest; gate stays last); main-only "already in ECR" warning only when `dist/chart` changed. **Next: 3-3**, `modules/session-bootstrap` + `session/bootstrap` (Terraform installs the operator from ECR and creates the `Session`).

### 2026-12-29: M1 step 5a-3-3 done ✅ (`session-bootstrap`: Terraform installs the operator and creates the Session)
**Goal:** at every session start, Terraform installs the session-operator into the fresh EKS cluster (chart from ECR, image pinned by digest) and creates the `Session` object. At destroy, the Session goes first, so the operator drains ALBs/NLBs/EBS before the cluster is deleted. (`buildwithlaks-infra` PR #23, merge `62b4f33`.)

```
live/core/ecr ─────────────────────┐ (repository_urls: no account ID in git)
live/core/network, kms ─► session/nat ─► session/eks ─► session/bootstrap   ← NEW
                                              │  cluster_name, endpoint, CA
                                              ▼
                              helm_release  "session-operator"  (OCI chart 0.1.0, image @sha256)
                              kubectl_manifest "Session"         (wait = true)
create: nat → eks → bootstrap        destroy: bootstrap (Session → operator) → eks → nat
```

**Concepts (3-3a)**
- **Separate unit, not more code in `eks-cluster`:** providers are configured *before* resources are created, so the helm/kubectl providers can't use the endpoint/CA of a cluster created in the same apply. In a separate unit, `dependency "eks"` hands over real values. General rule: infrastructure and what runs on it live in different states.
- **EKS login = exec, a fresh token per call.** An EKS token is a presigned STS `GetCallerIdentity` URL (`k8s-aws-v1.<base64>`), made locally from your AWS credentials; EKS asks STS who signed it, then checks the access entries (`admin`, `ci` → ClusterAdmin, API mode). Valid **15 min, fixed by EKS, not configurable**: it's a bearer token with no revocation, so short expiry *is* the revocation. Don't confuse it with the AWS credentials (1-12 h, configurable). `data "aws_eks_cluster_auth"` fetches ONE token at plan time, so a long apply or a slow drain at destroy fails halfway with `Unauthorized`; `exec { command = "aws", args = ["eks","get-token",…] }` asks for a new one on every call, like kubectl's kubeconfig.
- **Finalizer = "don't delete me yet".** Deleting an object with a finalizer only sets `deletionTimestamp`; it disappears when the controller that added it removes it. Analogy: the Session is the rental contract, the operator the removal company, the cluster the building. Fire the removal company before the flat is empty → the contract never ends (destroy hangs) or the building is demolished with furniture inside (orphaned ALBs/NLBs keep billing).
- **`wait = true`** on the Session: Terraform waits until the object is *really* gone (operator drained and removed the finalizer), not just "deletion requested". **`depends_on = [helm_release.operator]`**: create operator → Session; destroy Session → operator.
- **Nodes pull from ECR with no new IAM:** the pinned EKS module (v21.30.2, `eks-managed-node-group/main.tf`) attaches `AmazonEC2ContainerRegistryReadOnly` to the node role; the kubelet pulls with the node role, through fck-nat (no VPC endpoints). The AWS-managed KMS key needs no grant. The *chart* is pulled by Terraform with your/CI's credentials, not by the nodes.

**Module `modules/session-bootstrap` (3-3b)**
- Providers pinned after checking releases: `hashicorp/helm ~> 3.3`, `alekc/kubectl ~> 3.0` (v3 = plugin framework, out 2 months, 4 patches; no old state to migrate), `aws ~> 6.75`.
- `ephemeral "aws_ecr_authorization_token"` (Terraform ≥ 1.10) feeds the helm provider's `registries` block: the `helm registry login` of 3-2c, with the password **never written to state** (a `data` source would store it for 12 h).
- One input `chart_repository_url` (`<registry>/adp/charts/session-operator`) → `split("/")[0]` = registry host, `dirname` = `oci://…/adp/charts`, `basename` = chart name.
- `local.eks_token_args` shared by both providers; kubectl provider `load_config_file = false`, so it never applies to whatever `~/.kube/config` points at (e.g. kind).
- `helm_release`: `atomic = true` (failed install rolled back), `wait = true` (Deployment Ready before the Session), `timeout = 300`, `set = [{ name = "manager.image.repository", value = "<repo>@<digest>" }]`. Helm provider v3 syntax: `set` and `kubernetes` are **attributes** (`= [{…}]`, `= {…}`); most blog posts still show v2 blocks.
- `kubectl_manifest` (not `kubernetes_manifest`: that one reads the CRD schema at **plan** time, and the CRD doesn't exist until Helm installs it in the same apply). Body built with `yamlencode({…})`, so validate checks the structure. `spec.drainTimeout` from `drain_timeout_minutes` (default 15, the CRD default; validation 1-60); `timeouts { delete = drain + 10m }`, so the operator gives up first (`DrainTimedOut`) and Terraform only fails if even that never happens.
- Validations: `chart_version` = X.Y.Z, `image_digest` = `sha256:<64 hex>`: typos fail at plan, before touching the cluster.
- No `aws` provider block (root.hcl generates it); no `protectedNamespaces` (the CRD default already contains `session-operator-system`). Checked in a scratch copy first: fmt, init, validate; Checkov has nothing to scan (no AWS resources).

**Unit `session/bootstrap` + CI (3-3c)**
- `dependency "eks"` with `mock_outputs` allowed for **`init`/`validate` only**: between sessions the eks state is empty. Not for `plan` (unlike `deploy-role`): a plan against `https://mock.eks.invalid` would time out confusingly; without a cluster it must fail loudly ("has no outputs"). `bW9jaw==` = base64 `mock`.
- `dependency "ecr"` has no mocks (ECR is a `live/` unit and always exists). `repository_urls["charts/session-operator"]` / `["session-operator"]` → no account ID in git.
- Pinned inputs, changed by PR: `chart_version = "0.1.0"`; `image_digest` = the **tagged** image index of the newest operator build (tag `ad7807d…`, merge of app PR #10). Containerd resolves the index to the arm64 image. Found with `sort_by(imageDetails[?imageTags], &imagePushedAt)[-1]`.
- `plan.sh` (step 4, session dry-runs): a session unit with a **`.ci-validate-only`** marker file runs `terragrunt validate` instead of `plan` → PR comment "🧪 validate ok (plan needs a live cluster: planned when a session starts)". Marker file instead of a hard-coded unit name: the unit declares it needs a cluster; Argo CD (M2) can reuse it. A failed plan of nat/eks is still reported as before.
- Lock file committed in the unit (`.terraform.lock.hcl`), never in `modules/`.
- PR #23 plan comment: every `live/` + `account/` unit `+0 ~0 -0`, bootstrap "validate ok", eks/nat dry runs +39/+11 unchanged. AI review: "No resource changes".

**Gotchas / lessons**
- Infra repo ruleset has **`strict: true`** ("require branches up to date"), unlike the app repo: after any merge, other open PRs are `BEHIND` and need a rebase + fresh checks ("2 of 2 required status checks are expected"). For Dependabot PRs comment `@dependabot rebase` (pushing to its branch yourself makes it stop maintaining the PR); for your own branch `git rebase origin/main` + `git push --force-with-lease`. Merge in an order that avoids rebasing twice.
- Merged Dependabot #22 (configure-aws-credentials 6.3.3, codeql-action 4.39.7; SHAs checked against the tags, an annotated tag needs one more lookup to reach the commit) and #21 (boto3 1.45.5, used only by the AI reviewer). Workflow/script-only merges don't start infra-apply (`paths:` = `account/`, `projects/`, `common.hcl`, `.terraform-version`).
- A leftover vim swap file (`.plan.sh.swp`) showed up as untracked: delete it, never commit it.

**Verify any time**
```bash
cd buildwithlaks-infra/projects/agentic-devops-platform/session/bootstrap
terragrunt run -- validate            # works between sessions (eks mocks)
terragrunt plan                       # fails on purpose without a session: "eks … has no outputs"
aws ecr describe-images --repository-name adp/session-operator \
  --query 'sort_by(imageDetails[?imageTags], &imagePushedAt)[-1].{tag:imageTags[0],digest:imageDigest}' --output table
```

**Next: 3-4**, shrink `session-down.sh` to the out-of-cluster leak sweep and settle how a session is started/stopped; then **3-5**, the first real session (operator Running, Session Active, destroy with no leaks, ≈ $0.40).

---

## 4. Done ✅ (2026-12-09): repo + https://buildwithlaks.com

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
| 4 | `common.hcl` + `account/root.hcl` (S3 state, `use_lockfile = true`, generated provider) ✅ | Terragrunt creates the encrypted, versioned state bucket on first run |
| 5 | `account/live/dns`: **import** the hosted zone; add CAA, SPF `-all`, DMARC `p=reject` ✅ | Zone in code; nobody else can issue certs or send mail as the domain |
| 6 | `account/live/github-oidc`: GitHub OIDC provider ✅ | One per account, shared by all projects |
| 7 | ✅ `projects/portfolio/modules/static-site`: ACM cert, private S3 + CloudFront (OAC), HTTPS redirect, TLS 1.2+, security headers, apex + `www` records | The site's infrastructure |
| 8 | ✅ Deploy role for the `buildwithlaks` repo (only this bucket + invalidation) | Push to `main` deploys the site, no keys |
| 9 | ✅ First page in `buildwithlaks/projects/portfolio/site/` + GitHub Actions workflow | Site live |
| 10 | ✅ Verify | `curl -I`, SSL Labs, securityheaders.com |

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

### Ideas backlog
- **AI Terraform plan reviewer — DECIDED: v1 in infra CI as step CI-6 (plan JSON → redact → LLM → advisory PR comment); v2 as an OpsPilot agent in P1 Layer 5/6 (2026-12-09):** infra CI saves the plan as JSON (`terraform show -json`) → an OpsPilot agent reviews it before the human approval click: flags destroys/replacements, IAM permissions getting wider, anything made public, cost change (Infracost), and suggests fixes as PR comments or a fix PR. Also explains failed applies. The agent never applies (core rule). Redact the plan before sending it to the LLM; promptfoo evals with known-bad plans. LLM choice later (via LiteLLM).

## 6. Useful commands
```bash
aws sso login
aws sts get-caller-identity
aws route53 list-hosted-zones
terraform init / plan / apply / destroy
cd projects/portfolio/live/prod/site && terragrunt plan / apply   # Terragrunt runs Terraform for you
tfenv list / tfenv install latest / tfenv use <ver>

# ECR images (5a-2)
aws ecr describe-images --repository-name adp/session-operator --output table
aws ecr describe-image-scan-findings --repository-name adp/session-operator --image-id imageTag=<sha>
gh secret list --repo laxmikanth80/buildwithlaks                 # names only, never values
gh run watch <run-id>                                             # follow a workflow run live

# Helm charts in ECR (5a-3)
REGISTRY="$(aws sts get-caller-identity --query Account --output text).dkr.ecr.us-east-1.amazonaws.com"
aws ecr get-login-password | helm registry login --username AWS --password-stdin "$REGISTRY"
helm show chart "oci://$REGISTRY/adp/charts/session-operator" --version 0.1.0   # metadata only
mkdir -p /tmp/c && helm pull "oci://$REGISTRY/adp/charts/session-operator" --version 0.1.0 --destination /tmp/c   # folder must exist
helm registry logout "$REGISTRY"
trivy config --severity HIGH,CRITICAL --ignorefile .trivyignore.yaml dist/chart   # same scan as CI (run in session-operator/)
```

**Terraform vs Terragrunt:** modules are the recipes (how to build); Terragrunt is the kitchen manager (which recipe, in which account, with which inputs, and where the state is filed).
