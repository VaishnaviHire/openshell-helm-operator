# Helm-wrapper PoC analysis

This document evaluates an Operator SDK Helm-based operator that vendors the
upstream OpenShell gateway chart and the OpenShell console chart, run on a local
kind cluster named `helm-wrapper-poc`. Every claim is labeled **OBSERVED**
(cluster experiment), **SOURCE** (code/docs citation), or **INFERRED**.

## Summary verdict

A Helm-wrapper controller is a thin installer: it turns a CustomResource `spec`
into `helm upgrade --install` of the chart baked into the operator image, reverts
some drift, and uninstalls on CR delete. It does **not** implement the RFC's
controlled gateway upgrade model (`Hold`, backup approval before DB migrations,
per-instance version pinning, least privilege, or a narrow validated API).

The wrapper is a reasonable xKS *install* mechanism for people who already
accept Helm as the source of truth. It is a poor substitute for the downstream
`install.py` lifecycle (preflight, identity immutability, secret/CA
bootstrapping, gateway-before-dashboard ordering, digest pins, history-max) and
a poor implementation of the RFC upgrade/Hold/backup goals. Chart version is an
operator-image property, not a CR field: rolling the operator upgrades every
`OpenShellGateway` immediately, with no per-CR hold.

`dryRunOption: server` stops the lookup/`randBytes` upgrade loop and makes
drift repair a real `ReconcileRelease` (E9). That does not add Hold, backup,
`--wait`, or a narrow API. Auto-rollback after a failed upgrade is still on by
default (E11) and would roll a migrated gateway back onto an older binary.

**Recommendation (INFERRED):** keep Helm as the xKS packaging format; do not
treat Operator SDK's Helm plugin as the installation-operator. A hybrid Go
controller on helm-operator-plugins still needs custom chart-selection for
per-CR Hold and custom code to actually *block* upgrades for backup approval
(`WithPreHook` errors are logged, not fatal). At that point most of the
"just wrap Helm" savings are gone.

## Chart and tool versions

| Artifact | Version | Digest / commit |
| --- | --- | --- |
| Gateway chart (previous, bundled in operator image `openshell-helm-operator:0.1.10`) | `0.1.10` | OCI `oci://quay.io/ai-openshell/charts/openshell:0.1.10` digest `sha256:b6f9327acd42c9f4628628c76c33b4264b5b7445c34eaaf57b9256b5e0c1fa5f` (Quay `start_ts` 2026-11-24). Upstream git tag `v0.1.10` = `152c59d3178039e3fbb4a5595f9fff7216a6be92`. |
| Gateway chart (latest stable, operator image `openshell-helm-operator:0.1.11`) | `0.1.11` | OCI digest `sha256:666adbafe3a89f304fb7e8b78145d12cfad8ecffbdd2cf687d2f41cecdf0bd0a` (Quay 2026-12-01). Upstream git tag `v0.1.11` = `2b03ec2d43c574ebe8df85426ddb7ceb98fc50c2`. |
| Console chart | `0.1.5` | OCI `oci://quay.io/ai-openshell/charts/console:0.1.5` digest `sha256:846dcc5faf4845629e594785f3fe1b7b1242f20a88bd080d41efcc7668eba63e`. |
| Upstream `main` at experiment time | `2b9b5356` | Chart.yaml still `0.0.0` (CI patches on release). Also published as `0.0.0-dev.2b9b535669d7348d109ca3193a8114eb30d53435`. |
| operator-sdk / helm-operator image | `v1.42.3` | commit `2016cae87253bef07444dd47c463bdbb27c44c48`. Helm-operator source is in-tree: `~/refs/operator-framework_operator-sdk/internal/helm`. |
| Helm | `v3.22.2` | |
| kind | `v0.33.0` (node `v1.37.0`) | |
| kubectl | `v1.36.5` | |

Older GHCR charts (`oci://ghcr.io/nvidia/openshell/helm-chart`) still exist
(e.g. `0.1.9`); Quay is the current publish location from `0.1.10` onward.
**OBSERVED** via `helm show chart` and the Quay tags API.

`0.1.10`→`0.1.11` release notes cover SSH host-key verification, default
resource budgets, read-only rootfs, and driver-launcher changes. They do **not**
describe a gateway SQL/schema migration. **SOURCE:** GitHub release body for
`v0.1.11`; `git log v0.1.10..v0.1.11` has no DB-migration commits.

## What the wrapper provides

### Generated surface

`operator-sdk init --plugins helm` plus `create api` produced:

- `watches.yaml` mapping `OpenShellGateway` → `helm-charts/openshell` and
  `OpenShellConsole` → `helm-charts/console`
- unstructured CRDs with `spec`/`status` `x-kubernetes-preserve-unknown-fields: true`
- a `Dockerfile` `FROM quay.io/operator-framework/helm-operator:v1.42.3` that
  `COPY`s `watches.yaml` and `helm-charts/` into the image
- default RBAC that **failed to generate** from the charts (**OBSERVED**
  warnings: Agent Sandbox preflight `fail()`, console `oidc.issuer` `fail()`),
  so the scaffolded ClusterRole was the generic pods/services/apps set

**SOURCE:** `Dockerfile`; `config/crd/bases/*.yaml`; operator-sdk log during
scaffold.

### Runtime behavior (helm-operator v1.42.3)

Reconcile decides install vs upgrade vs uninstall vs drift-reconcile:

1. If the CR is deleting and has finalizer `helm.sdk.operatorframework.io/uninstall-release`, call Helm uninstall (**SOURCE:** `internal/helm/controller/reconcile.go` `uninstallFinalizer`, deletion branch ~L123).
2. `Sync()` loads Helm history; if no deployed release, `InstallRelease()` (**SOURCE:** `internal/helm/release/manager.go` `Sync` L102–L141, reconcile.go L237).
3. If deployed manifest ≠ candidate dry-run upgrade manifest, `UpgradeRelease()` (**SOURCE:** `manager.go` L137–L139 `if deployedRelease.Manifest != candidateRelease.Manifest`).
4. Else `ReconcileRelease()` three-way-patches live objects back to the deployed manifest (**SOURCE:** `manager.go` `ReconcileRelease` L265–L314).

CR `spec` is the Helm values map; `watches.yaml` `overrideValues` merge on top
(**SOURCE:** `internal/helm/release/manager_factory.go` L70–L79).

Supported CR annotations (**SOURCE:** `reconcile.go` L68–L71 and
`website/content/en/docs/building-operators/helm/reference/advanced_features/annotations.md`):

| Annotation | Effect |
| --- | --- |
| `helm.sdk.operatorframework.io/upgrade-force` | `helm upgrade --force` |
| `helm.sdk.operatorframework.io/uninstall-wait` | wait until manifest objects are gone |
| `helm.sdk.operatorframework.io/reconcile-period` | minimum requeue interval |
| `helm.sdk.operatorframework.io/rollback-force` | default true; rollback `--force` after failed upgrade |

There is **no pause / Hold / skip-upgrade annotation** in this helm-operator
version (**SOURCE:** grep of `internal/helm` for `pause` returned none;
watches.yaml fields are `chart`, `overrideValues`, `selector`,
`reconcilePeriod`, `dryRunOption`, `watchDependentResources`).

Status conditions are Helm-lifecycle only: `Initialized`, `Deployed`,
`ReleaseFailed`, `Irreconcilable`, plus `status.deployedRelease.{name,manifest}`.
Reasons: `InstallSuccessful`, `UpgradeSuccessful`, `UninstallSuccessful`,
`InstallError`, `UpgradeError`, `ReconcileError`, `UninstallError`.
(**SOURCE:** `internal/helm/internal/types/types.go` L61–L84.)
There is no app-level Ready/Available, no chart version field, no image digest
in status. **OBSERVED** E1: conditions were `Initialized=True` and
`Deployed=True/InstallSuccessful` then `UpgradeSuccessful`; the gateway pod
became `1/1 Ready` separately.

Chart version is bound to the operator image: `loader.LoadDir(chartDir)` where
`chartDir` comes from `watches.yaml` `chart: helm-charts/openshell`, copied in
the Dockerfile (**SOURCE:** `manager_factory.go` L56–L57; `Dockerfile`).
Changing the chart requires a new operator image and a Deployment rollout.

Helm `helm.sh/resource-policy: keep` is honored on uninstall (**SOURCE:**
`internal/helm/manifestutil/resource_policy.go`; **OBSERVED** E6).

Dependent-resource watches are on by default (**SOURCE:** `watches.go` L115–L117),
so edits/deletes of chart objects requeue the CR.

### Kind/xKS install (E1)

With Agent Sandbox CRDs (`kubectl apply` of
`https://github.com/kubernetes-sigs/agent-sandbox/releases/latest/download/sandbox.yaml`,
API `agents.x-k8s.io/v1beta1`) and kind's default StorageClass `standard`:

- Creating `OpenShellGateway/openshell` installed Helm release `openshell`
  chart `openshell-0.1.10`.
- Certgen **pre-install** hook ran (`Job/openshell-certgen`, image
  `quay.io/ai-openshell/gateway:0.1.10`) and created `openshell-server-tls`,
  `openshell-client-tls`, `openshell-jwt-keys`.
- Gateway `StatefulSet/openshell` became `1/1 Ready` on
  `quay.io/ai-openshell/gateway:0.1.10`.
- KEK Secret `openshell-credential-storage-key-encryption-key` was created
  with `helm.sh/resource-policy: keep`.
- ClusterRole `openshell-node-reader-openshell` was created (operator needed
  `bind`/`escalate` on `rbac.authorization.k8s.io` — added by hand because
  generation failed).

**OBSERVED.**

### Perpetual Helm upgrades (important)

After install, helm-operator logged `Upgraded release` about every 5 seconds
(`force: false`) and re-ran certgen **pre-upgrade** hooks. Helm history grew
from revision 1 to 30+ in ~2 minutes. Secret *contents* (KEK/JWT/TLS hashes)
did **not** change.

**OBSERVED.** **INFERRED** cause: `Sync()` treats any candidate-vs-deployed
manifest diff as an upgrade (`manager.go` L137–L139). Candidate is a Helm
upgrade **dry-run** (`getCandidateRelease`, `manager.go` L159–L166) with
`watches.yaml` `dryRunOption` unset. Helm client dry-run does not execute
`lookup`, so `credential-storage-key-encryption-key-secret.yaml`'s
`randBytes 32` renders a new value every pass, so the manifest always diffs.
Hook Jobs with `hook-delete-policy: before-hook-creation,hook-succeeded` then
churn and requeue via dependent watches.

This is the Helm-wrapper interacting badly with this chart's `lookup` +
`randBytes` + hooks. E1–E8 ran with the default (client) dry-run so that
behavior stayed visible.

E9 set `watches.yaml` `dryRunOption: server` on both kinds, rebuilt the
0.1.11 operator image (chart already vendored in that image from E5), and
redeployed. Helm history for `openshell` stayed at revision 32 for three
minutes; logs were `Reconciled release` only, never `Upgraded release`.
**OBSERVED.** This is the committed baseline.

## How gateway upgrades work with this pattern

End-to-end, as implemented:

1. Engineer vendors chart version N in `helm-charts/` and builds operator
   image tag N. **SOURCE:** Dockerfile COPY.
2. `make deploy IMG=...:N` rolls the operator Deployment. **OBSERVED** E5.
3. On becoming leader, the controller lists all CRs of the GVK and reconciles
   each. `Sync()` sees chart/appVersion (and default values) in the new image
   ≠ deployed release → `UpgradeRelease()` for **every** CR. **OBSERVED** E5:
   both `openshell/openshell` (annotated
   `helm.sdk.operatorframework.io/pause=true`,
   `helm.sh/upgrade-policy=hold`) **and** `e3-invalid/typo` (no annotations)
   moved `openshell-0.1.10` → `openshell-0.1.11` and
   `quay.io/ai-openshell/gateway:0.1.10` → `:0.1.11`.
4. Helm runs chart hooks (`pre-upgrade` certgen). **OBSERVED** E5 Job ran;
   TLS/JWT/KEK hashes unchanged (certgen is additive/idempotent when Secrets
   already exist — **INFERRED** from hashes + certgen args).
5. Workload rolls because `appVersion` drives default image tags. **OBSERVED**
   pod UID changed (`0b421fb7…` → `23e5cc82…`).
6. There is no backup step, no `Hold`, no per-CR target version, no wait for
   admin approval.

If a future chart **did** include a DB migration, helm-operator would still
issue `helm upgrade` as soon as the operator image rolled. The gateway
process would apply migrations on startup with no backup gate. **INFERRED**
from reconcile flow + absence of any backup API in helm-operator;
**SOURCE:** no migration notes in v0.1.11, so E5 itself did not exercise a
schema migration.

`install.py` by contrast pins `--history-max 5`, `--wait --wait-for-jobs`,
and a human-run `helm upgrade` of a specific OCI version
(**SOURCE:** `deploy/rhoai/install.py` `Installer.install` ~L1396–L1415).

## Shortcomings vs RFC goals

| RFC goal | Wrapper result | Label |
| --- | --- | --- |
| Controlled gateway upgrades including `Hold` | Chart version = operator image. All CRs upgrade on operator rollout. Tried `helm.sdk.operatorframework.io/pause`, `operator-sdk.helm.pause`, `helm.sh/upgrade-policy=hold`; none held. No pause annotation exists in helm-operator. | OBSERVED + SOURCE |
| Backup approval before DB migrations | No hook point before upgrade other than chart `pre-upgrade` Jobs (certgen). No CR field or annotation for backup. 0.1.10→0.1.11 had no DB migration. | OBSERVED (no gate) + INFERRED (migration case) |
| KEK / JWT / TLS preservation | KEK `lookup` + `helm.sh/resource-policy: keep`. JWT/TLS created by certgen, not in Helm manifests, so they survive uninstall and were not rotated across E2/E5/E6. Perpetual upgrades re-run certgen but hashes stayed stable in this run. Preservation is **chart** behavior, not operator policy. | OBSERVED |
| Retain-on-delete | KEK kept (annotation). JWT/TLS survived (not Helm-owned). PVCs survived (StatefulSet volumeClaimTemplates). Helm release, STS, Services, ClusterRole gone. Extra PVC from a transient scale-to-2 (`openshell-data-openshell-1`) also retained. | OBSERVED |
| Meaningful status | Helm conditions + giant `deployedRelease.manifest`. No Ready/degraded/image/chart-version/migration. Notes stuffed into `Deployed.message`. | OBSERVED + SOURCE |
| Narrow validated API | CRD spec is free-form (`x-kubernetes-preserve-unknown-fields: true`). Typos (`reeplicaCount`) persist and are ignored. `replicaCount: "not-a-number"` was **admitted**. Chart `fail()` runs at reconcile, not admission (`ReleaseFailed/InstallError`). | OBSERVED + SOURCE |
| Least privilege | Generated RBAC missed ClusterRoles/Jobs/NetworkPolicies. Running required `*` on secrets, create ClusterRole/Binding, **`bind` and `escalate`**. Operator is effectively cluster-admin for RBAC plus wildcard secrets. Chart's own ClusterRole is a separate SA (`openshell`). | OBSERVED |
| No `--wait`; `Deployed` while unhealthy | Install/upgrade never set Helm `Wait`. `Deployed=True` means "Helm recorded a deployed release", not Ready. E10: nonexistent `gateway.image.tag` left the CR `Deployed=True` for two minutes while certgen was `ImagePullBackOff` and Helm was `pending-upgrade`; later `Deployed=True/InstallSuccessful` while the gateway pod itself was `ImagePullBackOff`. | SOURCE + OBSERVED E10 |
| Auto-rollback after failed upgrade | On `ErrUpgradeFailed`, helm-operator calls `manager.RollBack` with `rollback-force` defaulting to **true** (`reconcile.go` L318–L327; annotation `helm.sdk.operatorframework.io/rollback-force`). E11: `server.dataStorageSize=2Gi` failed on immutable `volumeClaimTemplates`; Helm created a `failed` revision then a `Rollback to N` revision every ~5s; CR `ReleaseFailed=True/UpgradeError` while `Deployed=True`; STS size stayed `1Gi`. For a migrating gateway this would roll back to an older binary against an already-migrated schema. Downstream README: "The new gateway migrates the database schema when it starts, and an older gateway cannot start against the migrated schema" (`~/refs/opendatahub-io_openshell/deploy/rhoai/README.md` L469–L470). E11 itself did not migrate a schema (apply failed before the pod rolled). | SOURCE + OBSERVED E11 + SOURCE downstream README |

## vs downstream `install.py`

Mapping of `Installer` responsibilities
(`~/refs/opendatahub-io_openshell/deploy/rhoai/install.py`) to the wrapper:

| `install.py` responsibility | Wrapper | Label |
| --- | --- | --- |
| `preflight` / `cluster_checks` (OpenShift version, default StorageClass, amd64, Agent Sandbox CRD, `kubectl auth can-i`, Route API) | Only what the *chart* `fail()`s (Agent Sandbox API via `Capabilities`, storage-class `lookup` in 0.1.11 install only). No OpenShift version, arch, can-i, Route wait. Kind ran because we installed Agent Sandbox ourselves. | SOURCE + OBSERVED |
| Namespace ownership label `openshell.ai/installer=odh-dashboard` and `--adopt-existing` | None. Helm release ownership annotations only. | SOURCE |
| Secret creation from files (DB URI `openshell-gateway-db`, OIDC `openshell-dashboard-oidc`, cookie secret) | None. Console chart requires a pre-existing OIDC Secret. RHOAI sample documents the names; operator does not create them. | SOURCE + OBSERVED E8 |
| OIDC CA ConfigMap from `ca_file` | None. Values may *name* `openshell-oidc-ca`; nobody creates it. | SOURCE |
| Immutable identity (`host`, OIDC issuer/audience/client id, DB backend) via `openshell-installer` ConfigMap | None. Any spec field can change; helm-operator will upgrade. Chart may `fail()` some combos (e.g. `workload.kind=deployment` without `externalDbSecret`) **after** admission. | SOURCE + OBSERVED E3 |
| Gateway-before-dashboard ordering and CA secret check (`openshell-client-tls` `ca.crt` after gateway helm) | No CR-to-CR dependency. Console chart `gateway.preflight` looks up **Service** `openshell`, not the TLS Secret, and not `OpenShellGateway`. Wrapper does not order reconciles. E8: console before Service → `InstallError` on lookup; console after Service → `InstallSuccessful` then client-dry-run `Irreconcilable`. E9c with server dry-run: `Deployed=True`, no `Irreconcilable`. | OBSERVED + SOURCE `console/templates/gateway-preflight.yaml` |
| `wait_for_route` Admitted | No OpenShift Route on kind. Status does not wait for Route. Helm-operator never sets `action.Install.Wait` / `action.Upgrade.Wait` (**SOURCE:** `internal/helm/release/manager.go` `InstallRelease` L169–L201, `UpgradeRelease` L213–L239; grep of `.Wait =` is empty). E10: CR stayed `Deployed=True` while Helm was `pending-upgrade` and `openshell-certgen` was `ImagePullBackOff` on a nonexistent tag; after a later re-install the CR was `Deployed=True/InstallSuccessful` while `openshell-0` was still `ImagePullBackOff`. | SOURCE + OBSERVED E1/E10 |
| `--history-max 5` | Helm default history. E1 produced 30+ revisions in minutes because of the client dry-run loop. E9 stopped that loop. E11 then produced ~2 Helm revisions every ~5s (failed upgrade + rollback) until the spec was reverted. | OBSERVED + SOURCE install.py L1413 |
| Version pinning by digest | `install.py` writes image digest maps from config. Wrapper passes through whatever is in CR spec; chart defaults to tag=`appVersion`. Samples for RHOAI include the example digests; operator does not enforce them. | SOURCE |
| Disconnected / mirrored registries | `overrideValues` can inject env-based values (**SOURCE:** watches override_values.md) but nothing in this PoC. No ImageContentSourcePolicy/ICSP handling. | INFERRED |
| OpenShift SCC (`runAsUser: null`, `podSecurityContext: null`) | Must be in CR spec (RHOAI sample does this). Not inferred from platform. | SOURCE `chart_values()` |
| `chart_values()` narrow overlay (`EXTRA_VALUES`) | CR spec is the full Helm values tree. | SOURCE |

RHOAI sample CRs (`config/samples/operator_v1alpha1_openshellgateway_rhoai.yaml`
and `*_openshellconsole_rhoai.yaml`) match `chart_values()` for
`config.example-rhoai-3.6-postgresql-keycloak.json` (hosts derived as
`{gateway,dashboard}-openshell-team.apps.example.com`).

`helm template` of those values:

- **Fails** without `--api-versions agents.x-k8s.io/v1alpha1` (Agent Sandbox
  preflight). **OBSERVED.**
- **Succeeds** with `--api-versions agents.x-k8s.io/v1alpha1 --api-versions route.openshift.io/v1`,
  rendering Deployment (not STS), Route, certgen Job, ClusterRole
  `openshell-node-reader-openshell-team`. **OBSERVED.**

What is still missing to *run* the RHOAI sample on kind (not attempted):
Route CRD, OpenShift SCC, Agent Sandbox operator already present but not the
Red Hat Build; PostgreSQL + Secret `openshell-gateway-db`; Keycloak + OIDC
Secret + CA ConfigMap; `registry.redhat.io` pull credentials. **INFERRED.**

## Mitigations and cost

| Mitigation | What it buys | Cost / honesty |
| --- | --- | --- |
| `watches.yaml` `dryRunOption: server` | Stops lookup/`randBytes` perpetual upgrades; console Service preflight lookup works; drift repair is `ReconcileRelease` (no new Helm revision) | Small; committed baseline; still not a Hold. **OBSERVED** E9 |
| `overrideValues` for image digest / registry | Disconnected pins without putting them in every CR | Image still coupled to operator build unless values come from env |
| Admission webhook / CEL on the CRD | Narrow API, reject `fail()` cases and identity changes at admit time | New code, certs, failure policy; duplicates chart validations |
| Hybrid Helm operator (Go + helm-operator-plugins, custom `releaseHook`) | Pre-upgrade backup, per-CR version annotation, skip upgrade | Essentially a custom operator; RFC's "don't expand into custom operators" objection applies |
| OLM channels / `skipRange` / manual approval | Cluster-wide operator upgrade gating | Still upgrades **all** CRs when the CSV is approved; no per-tenant Hold |
| Separate operator Deployment per version + watches `selector` | Crude Hold: only labeled CRs bind to a given operator | Operational explosion; RBAC still cluster-wide |
| Keep `install.py` (or a plain Helm action) for OpenShift | Already implements identity, secrets, ordering, preflight | Not an xKS operator; human-run |

None of these recover a RFC-quality upgrade controller without writing
real reconciliation policy. The Helm wrapper's remaining value is: **one
image that can helm-install the existing charts on vanilla Kubernetes**,
with `ReconcileRelease` drift repair once `dryRunOption: server` is set.


## Hybrid operator on helm-operator-plugins

Read-only clone: `~/refs/operator-framework_helm-operator-plugins` tag
`v0.9.0`. The "fair wrap Helm" alternative is a small Go operator that
constructs `pkg/reconciler.Reconciler` rather than using the in-tree
helm-operator binary. Citations below are `pkg/reconciler/reconciler.go`
unless noted.

The stock helm-operator-plugins binary (`internal/cmd/helm-operator/run/cmd.go`
L161–L173) already sets `WithChart`, `WithGroupVersionKind`,
`WithOverrideValues`, `WithSelector`, `SkipDependentWatches`,
`WithReconcilePeriod`, and default install/upgrade/uninstall annotations.
It does **not** set `WithPauseReconcileHandler`. Candidate dry-run already
uses `DryRunOption = "server"` (`getReleaseState` L825–L828), so the E1
lookup/`randBytes` loop would not reproduce on this library. Failed-upgrade
rollback is still on by default with `Force = true`
(`pkg/client/actionclient.go` L129–L139, L295–L297). Default install/upgrade
annotations are description / disable-hooks / upgrade-force — **not** `Wait`
(`pkg/annotation/annotation.go` L51–L52).

`WithChart` is required and stores **one** `chart.Chart` on the reconciler
(L228–L236). Pause therefore cannot mean "keep managing chart 0.1.10 while
the operator image also contains 0.1.11". A real per-CR Hold needs multiple
embedded charts plus selection logic (custom code), or multiple controllers
each with `WithChart` + `WithSelector`.

| Option | RFC goal it helps | What remains custom code |
| --- | --- | --- |
| `WithChart` (L228–L236) | Bind one vendored chart to one GVK | Per-CR chart **version**. Hold at an older chart is not a values tweak; you must embed N charts and choose among them (or run N reconcilers). |
| `WithPauseReconcileHandler` / `PauseReconcileIfAnnotationTrue` (L443–L467; applied L618–L636) | Crude freeze: annotation `true` skips **all** reconcile and returns. Status is set to `Paused=True` and other conditions Unknown. | Not Hold. Pause skips install, upgrade, **and** `doReconcile` drift repair (L624–L634). Config changes and deleted Services stay drifted until unpaused. Default binary does not register a pause handler (`internal/cmd/helm-operator/run/cmd.go` L161–L173). |
| `WithPreHook` (L470–L477; run L700–L704) | Inspect CR + values immediately before install/upgrade/uninstall/reconcile | **Cannot gate upgrades.** Hook errors are logged and ignored (`log.Error(err, "pre-release hook failed")` L701–L703). Backup-before-migration needs a fork or wrapping `doUpgrade`. |
| `WithPostHook` (L480–L486; run L727–L731) | Observe the release after a non-uninstall action (e.g. emit events, scrape status) | Errors also logged only (L728–L730). Cannot implement `--wait`/Ready: hooks run after Helm returns, and Helm is not configured to wait. |
| `WithMaxReleaseHistory` (L366–L377) | Match `install.py --history-max 5` (default in library is 10) | Does not stop E11-style fail/rollback churn; it only caps stored revisions. |
| `WithValueTranslator` / `WithValueMapper` (L489–L523; mapper deprecated) | Map a typed CR to Helm values; inject digest pins; drop unknown fields | Narrow API still needs a structured CRD + admission. Translator cannot refuse an operator-image chart bump. |
| `WithInstallAnnotations` / `WithUpgradeAnnotations` (L380–L419) | Per-CR Helm action flags (force, disable-hooks, description). You *could* implement a custom `Wait` annotation because the interface is generic. | Defaults do not set `Wait`. Even with a custom Wait annotation, Hold/backup/version pin are still missing. Rollback-on-failure stays in the action client, not these annotations. |
| `helmclient.WithFailureRollbacks(false)` on the ActionClientGetter (`pkg/client/actionclient.go` L129–L139) | Avoid automatic `helm rollback` onto an older gateway after a failed migrating upgrade | Library-level switch, not a CR field; the hybrid operator must then surface the failed release and the manual recovery steps itself. Not available in the operator-sdk helm-operator binary, where only `rollback-force` (the `--force` flag) is configurable. **SOURCE** |
| `WithSelector` (L526–L532) | Run several operator Deployments/reconcilers, each watching a label subset | Operational Hold: label `openshell.ai/chart=0.1.10` sticks a CR to an old operator. Requires shipping N operator images, N sets of RBAC, and a promotion workflow. Least-privilege and backup still unsolved. |

**INFERRED:** helm-operator-plugins is a better *library* than the
helm-operator binary (server dry-run, history cap, optional pause), but it
does not implement RFC Hold or backup. Pause freezes the whole release.
Per-CR "stay on 0.1.10 while others move to 0.1.11" is multiple charts plus
selection — custom code either way.

## What the downstream RHOAI install would look like with the wrapper

Two CRs, already mapped from `install.py` `chart_values()` for
`config.example-rhoai-3.6-postgresql-keycloak.json`:

1. `config/samples/operator_v1alpha1_openshellgateway_rhoai.yaml` —
   `OpenShellGateway/openshell` in `openshell-team` (Deployment + Route +
   PostgreSQL `server.externalDbSecret`, digest-pinned RHOAI images).
2. `config/samples/operator_v1alpha1_openshellconsole_rhoai.yaml` —
   `OpenShellConsole/openshell-dashboard` in the same namespace (oauth2-proxy
   Dashboard + Route). Set `gateway.preflight.enabled=true` only after the
   gateway Service exists, or rely on `dryRunOption: server` so lookup works
   once the Service is there (E9c).

The operator does not replace `install.py`. An admin/installer must still do
the following **outside** the operator, in order:

1. OpenShift 4.20+ amd64, OVN-Kubernetes, default StorageClass
   (**SOURCE:** `deploy/rhoai/README.md` prerequisites).
2. Install the Red Hat Build of Agent Sandbox Operator. The chart only
   `fail()`s if the CRD is missing.
3. Cluster pull credentials (or disconnected mirror) for
   `registry.redhat.io/rhoai` and the oauth2-proxy image.
4. Create namespace `openshell-team` (wrapper will not label it
   `openshell.ai/installer=odh-dashboard`).
5. Provision PostgreSQL 15+ reachable from that namespace; create Secret
   `openshell-gateway-db` with key `uri`.
6. Deploy an OIDC provider (example: Keycloak) with a confidential PKCE S256
   browser client; register the Dashboard redirect URL.
7. Create Secret `openshell-dashboard-oidc` with `client-secret` and
   `cookie-secret`.
8. If the issuer uses a private CA, create ConfigMap `openshell-oidc-ca` with
   `ca.crt`.
9. Apply the Gateway CR. Wait yourself for the gateway Deployment/STS and for
   certgen to write `openshell-server-tls` / `openshell-client-tls` — the
   wrapper does not `--wait` and does not order CRs (E8, E10).
10. Apply the Console CR. Confirm `openshell-client-tls` `ca.crt` exists;
    the console chart does not check it.
11. Before any later operator-image bump that vendors a migrating gateway
    chart: back up PostgreSQL and the KEK Secret
    (`openshell-credential-storage-key-encryption-key`). There is no Hold
    and a failed upgrade will `helm rollback --force` (E5, E11).

## Experiment index

See [EXPERIMENTS.md](EXPERIMENTS.md) for commands and trimmed output.

| ID | Result | One line |
| --- | --- | --- |
| E1 install | **PASS** | SQLite gateway Ready `1/1`; CR `Deployed/InstallSuccessful`; certgen ran; status is Helm-only. |
| E2 spec change | **PASS** | Resource patch rolled the STS/pod; Helm upgrade; KEK/JWT/TLS hashes unchanged. |
| E3 invalid spec | **PASS** (shows the gap) | `fail()` → `ReleaseFailed/InstallError` after admit; typos preserved; no webhook. |
| E4 drift | **PASS** (attribution corrected by E9b) | During E1–E8 the revert coincided with the upgrade loop. E9b (loop off): STS scale reverted in 5s via `Reconciled release`, no new Helm revision; Service ~60s; ConfigMap ~50s. |
| E5 operator upgrade | **PASS** (shows the gap) | All CRs → chart 0.1.11 despite pause annotations; pod restarted; secrets preserved; no Hold; no DB migration in this pair. |
| E6 delete | **PASS** | Uninstall finalizer; KEK/JWT/TLS/PVCs remain; recreate reused same KEK UID/hash. |
| E7 multi-CR | **PASS** | Distinct names in one ns work (ClusterRole includes name+ns) but share TLS Secret names; `fullnameOverride: openshell` collides; one-CR-per-ns ClusterRoles do not collide. |
| E8 console ordering | **PASS** (shows the gap) | Wrapper has no CR dependency; chart Service lookup only. Client dry-run then marked `Irreconcilable`; E9c with server dry-run and `gateway.preflight.enabled=true` is `Deployed=True` with no `Irreconcilable`. |
| E9 server dry-run | **PASS** | Loop stopped (rev 32 for 3 min); drift restored by `Reconciled release` with no new revision; console `Irreconcilable` gone. |
| E10 bad image tag | **PASS** | `gateway.image.tag=does-not-exist` → certgen `ImagePullBackOff`; Helm `pending-upgrade`; CR stayed `Deployed=True` for 2 min. |
| E11 immutable STS | **PASS** | `dataStorageSize=2Gi` fail + `Rollback to N` every ~5s; `ReleaseFailed/UpgradeError`; CR stays in retry loop until spec reverted. |
