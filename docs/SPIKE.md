# Hybrid OpenShell gateway operator spike

Throwaway Go controller using `operator-framework/helm-operator-plugins`
`pkg/client` to render the **upstream** OpenShell gateway chart. Branch
`hybrid-spike`, kind cluster `hybrid-spike`. Claims are labeled **OBSERVED**,
**SOURCE**, or **INFERRED**. Backup-before-migration for `0.1.10→0.1.11` is
**SIMULATED** (that chart pair has no real DB migration).

Worktree: `~/openshell-helm-operator-hybrid` (from `main`). The
`helm-wrapper-poc` branch and cluster were not modified.

## Verdict

A hybrid operator **can** give per-gateway upgrade control (Hold + wave
approval) across many namespaced gateways in one cluster, with the chart
remaining the source of manifests. It is **not** a small wrap of
`pkg/reconciler`: `WithChart` is one chart per reconciler, pause freezes
drift repair, and pre-hooks cannot block. Custom code for chart selection,
Hold/backup gate, values translation, and Ready status is the product.

Relative to the Helm-wrapper PoC (`docs/ANALYSIS.md` on `helm-wrapper-poc`):

| RFC | Wrapper | Hybrid spike |
| --- | --- | --- |
| R1 per-gateway Hold | FAIL (operator image upgrades all CRs) | **PASS** H2/H3 |
| R2 backup gate | FAIL | **PASS** (SIMULATED) H2/H4 |
| R3 narrow admission API | FAIL (free-form spec) | **PASS** H6 |
| R4 isolation + honest Ready | FAIL (`Deployed` ≠ Ready; rollback loop) | **PASS** H1/H5 (retries without rollback) |
| R5 names / privilege | partial (TLS collide; bind/escalate) | **partial** — same TLS collide; bind/escalate still required |
| R6 chart is source of manifests | PASS | **PASS** (vendored upstream charts, values overlay only) |

## Chart and tool versions

| Artifact | Version | Digest |
| --- | --- | --- |
| Gateway chart 0.1.10 | `oci://quay.io/ai-openshell/charts/openshell:0.1.10` | OCI `sha256:b6f9327acd42c9f4628628c76c33b4264b5b7445c34eaaf57b9256b5e0c1fa5f` (**OBSERVED** `helm pull`) |
| Gateway chart 0.1.11 | `:0.1.11` | OCI `sha256:666adbafe3a89f304fb7e8b78145d12cfad8ecffbdd2cf687d2f41cecdf0bd0a` (**OBSERVED**) |
| helm-operator-plugins | v0.9.0 | clone `~/refs/operator-framework_helm-operator-plugins` |
| Helm | v3.22.2 | |
| kind | v0.33.0 (node v1.37.0) | |
| operator-sdk (scaffold only) | v1.42.3 | |
| Go | 1.27.4 (module `go 1.25.0`) | |

Vendored under `charts/openshell/0.1.10` and `charts/openshell/0.1.11`. See
`charts/DIGESTS.txt`.

## Step 5 — route chosen (key finding)

**Route:** custom `OpenShellGatewayReconciler` +
`helm-operator-plugins/pkg/client.ActionClientGetter` (`Install` / `Upgrade` /
`Uninstall` / `Reconcile`). **Not** `pkg/reconciler.Reconciler`.

Why `pkg/reconciler` cannot do per-CR chart selection cleanly (**SOURCE**,
tag v0.9.0):

1. `WithChart` is required and stores **one** `chart.Chart` on the reconciler
   (`pkg/reconciler/reconciler.go` L228–L236). `validate()` rejects a nil
   chart (L969–L976).
2. Every Helm action uses that single `r.chrt`: values coalesce (L751),
   candidate dry-run upgrade (L830), `doInstall` (L849), `doUpgrade` (L889).
3. `WithSelector` (L526–L532) only filters **which CRs** a reconciler
   watches. It does not choose a chart. N reconcilers × N charts would still
   need a policy controller to set labels for Hold/approval, plus the stock
   status is Helm-lifecycle only (`Deployed` / `ReleaseFailed`), not
   Ready / UpgradeBlocked.
4. `WithPauseReconcileHandler` (L443–L467, applied L618–L636) skips install,
   upgrade, **and** `doReconcile` drift repair. That is not Hold.
5. `WithPreHook` errors are logged and ignored (L700–L703:
   `"pre-release hook failed"`). They cannot implement the backup gate.
6. Candidate dry-run is already `DryRunOption = "server"` (L825–L828).
   Failed-upgrade rollback defaults **on** (`pkg/client/actionclient.go`
   L129–L139, L285–L314); we disable it with
   `helmclient.WithFailureRollbacks(false)`.

**INFERRED:** a selector-per-chart-version deployment is an operational
Hold (ship N operator images), not a single hybrid operator. This spike
embeds both charts and selects in-process.

## Design (spike)

- CRD `openshellgateways.gateway.openshell.ai` (`OpenShellGateway`, namespaced).
  Narrow spec: `version` (enum 0.1.10/0.1.11, empty = operator default),
  `upgradeStrategy` Automatic|Hold, `upgradeApproval.approvedVersion`,
  `databaseMode` sqlite|postgresql (CEL immutable), `externalDbSecretName`,
  `storageSize`, `resources`, `replicas`. No image fields. Unknown fields
  rejected (no `x-kubernetes-preserve-unknown-fields`).
- Operator default via env `DEFAULT_CHART_VERSION` (H1: `0.1.10`, H2: `0.1.11`).
- Static table `RequiresBackupApproval["0.1.11"]=true` (**SIMULATED**).
  First install (no current version) applies target immediately; gates apply
  only to upgrades.
- Values: `fullnameOverride`/`nameOverride` = CR name. SQLite kind
  values match the wrapper sample (Agent Sandbox preflight, cluster RBAC,
  certgen, `allowUnauthenticatedUsers`).
- Helm: server-side dry-run to decide upgrade vs `Reconcile`; history max 5;
  no auto-rollback.
- Ready from StatefulSet/Deployment `readyReplicas`.

## Permissions (hand-written `config/rbac/role.yaml`)

| Rule | Why |
| --- | --- |
| CR get/list/watch/update/status/finalizers | reconcile |
| secrets create/get/list/watch/update/patch/delete | Helm release storage + KEK/TLS/JWT |
| pods/services/configmaps/PVCs/SAs | chart objects + Ready |
| apps STS/Deploy/RS/controllerrevisions | chart workload + drift |
| batch jobs | certgen hooks |
| networkpolicies, PDBs, HPA | chart templates |
| **rbac roles/clusterroles + `bind` + `escalate`** | chart ClusterRole `*-node-reader-*` includes TokenReview; creating/binding those rules requires escalate/bind (**OBSERVED** same as wrapper) |
| storageclasses get/list | chart 0.1.11 storageClass preflight lookup |
| gateway API / OpenShift routes | unused on kind SQLite; present in templates |

The operator is **not** least-privilege. `bind`/`escalate` is the
privilege to call out: it can create ClusterRoles it does not itself need
to *use*.

## Custom Go LOC (excluding `zz_generated*` and tests)

Total hand-written Go: **1026** lines.

| Concern | Lines | Files |
| --- | --- | --- |
| Chart selection (embed + load two charts) | 69 | `charts/embed.go` |
| Gate / Hold / target vs apply version | 76 | `internal/controller/policy.go` |
| Values translation | 77 | `internal/controller/values.go` |
| Status / Ready from STS | 130 | `internal/controller/status.go` |
| Other (Helm actions, reconciler, main, CRD types) | 674 | `helm.go` 98, `openshellgateway_controller.go` 184, `cmd/main.go` 211, `openshellgateway_types.go` 145, `groupversion_info.go` 36 |

Generated deepcopy 148 + scaffold tests 200 are excluded. Chart YAML is
vendored, not counted.

**INFERRED:** Hold + backup + per-CR version is ~150 lines. The rest is
typed CRD, Helm client wiring, Ready, and scaffold `main`. Once you leave
stock `pkg/reconciler`, most of the “just wrap Helm” savings are gone —
same conclusion as the wrapper analysis, now measured.

## Experiments

Cluster: kind `hybrid-spike` (Kubernetes v1.37.0).
Operator namespace: `openshell-hybrid-operator-system`.
Kube context: `kind-hybrid-spike`.
Evidence: `/tmp/hybrid-logs` (not committed).

Agent Sandbox CRDs: `kubectl apply` of
`https://github.com/kubernetes-sigs/agent-sandbox/releases/latest/download/sandbox.yaml`
(`sandboxes.agents.x-k8s.io` v1beta1). **OBSERVED.**

Secret integrity is a 16-hex SHA-256 of the sorted `data` map plus UID
prefix. Values are never printed.

### 0. Bring-up

```bash
git worktree add -b hybrid-spike ~/openshell-helm-operator-hybrid main
# vendor charts, operator-sdk init go/v4, create api gateway/v1alpha1
kind create cluster --name hybrid-spike   # helm-wrapper-poc left running
CGO_ENABLED=0 go build -o bin/manager cmd/main.go
docker build -t openshell-hybrid-operator:spike .
kind load docker-image openshell-hybrid-operator:spike --name hybrid-spike
# kustomize build config/default | kubectl apply
```

Operator log:

```text
loaded embedded charts  {"versions": ["0.1.10", "0.1.11"], "default": "0.1.10"}
Starting workers  {"controller": "openshellgateway", "worker count": 1}
```

### H1 — install, operator default 0.1.10

```bash
kubectl create namespace team-a   # also team-b, team-c
kubectl apply -n team-a -f config/samples/team-a.yaml   # Automatic
kubectl apply -n team-b -f config/samples/team-b.yaml   # Hold
kubectl apply -n team-c -f config/samples/team-c.yaml   # Automatic
```

~22s later all three `Ready=True/WorkloadReady` `StatefulSet … ready 1/1`,
`current=0.1.10 target=0.1.10`, Helm revision 1 `openshell-0.1.10`,
image `quay.io/ai-openshell/gateway:0.1.10`. CR Ready was False until the
pod was 1/1. **OBSERVED.**

| ns | pod uid prefix | KEK hash |
| --- | --- | --- |
| team-a | a736f418 | 3c4ef4c26148fb19 |
| team-b | 09c56b7a | ac85b6f30708a0ec |
| team-c | 3bcafe4c | 02545e4399ba4cb0 |

**PASS.**

### H2 — operator default → 0.1.11 (no gateway restart)

```bash
kubectl -n openshell-hybrid-operator-system set env deploy/openshell-hybrid-operator-controller-manager DEFAULT_CHART_VERSION=0.1.11
```

New operator: `default: "0.1.11"`. After reconcile:

```text
team-a  current=0.1.10 target=0.1.11 Ready=True  UpgradeBlocked=AwaitingBackupApproval
        SIMULATED backup gate: target 0.1.11 requires upgradeApproval.approvedVersion=0.1.11
team-b  current=0.1.10 target=0.1.11 Ready=True  UpgradeBlocked=Held
team-c  current=0.1.10 target=0.1.11 Ready=True  UpgradeBlocked=AwaitingBackupApproval
Helm revision still 1 / openshell-0.1.10 for all three
pod UIDs unchanged (uid_changed=NO)
image still :0.1.10
```

**PASS.** Operator upgrade did not upgrade gateways. **OBSERVED.** Contrast
wrapper E5 (all CRs moved to 0.1.11 despite pause annotations).

### H3 — Held gateway still managed (team-b)

Patch `spec.resources` requests/limits. Helm revision 1→2 still
`openshell-0.1.10`. STS resources applied; image stayed `:0.1.10`.
`UpgradeBlocked=Held`.

Delete Service `openshell` and ConfigMap `openshell-config`. Both recreated
with new UIDs within ~10s; Helm revision **stayed 2** (drift repair via
`ActionClient.Reconcile`, not Upgrade). **OBSERVED.**

**PASS.** Hold is not pause: config + drift repair continue on the old chart.

### H4 — approval wave (team-a only)

```bash
kubectl -n team-a patch osgw openshell --type merge -p \
  '{"spec":{"upgradeApproval":{"approvedVersion":"0.1.11"}}}'
```

~10s: team-a `current=0.1.11` Ready, Helm rev 2 `openshell-0.1.11`, pod
rolled (`a736f418` → `eab97083`), image `:0.1.11`.

team-c still `0.1.10` `AwaitingBackupApproval`. team-b still Held `0.1.10`.

team-a KEK/JWT/TLS hashes **unchanged** (same 16-hex and UID prefix as H1).
**OBSERVED.**

**PASS.**

### H5 — failure isolation (team-c)

```bash
kubectl -n team-c patch osgw openshell --type merge -p \
  '{"spec":{"upgradeApproval":{"approvedVersion":"0.1.11"},"storageSize":"2Gi"}}'
```

```text
Failed=True/UpgradeError
  cannot patch "openshell" with kind StatefulSet: spec.volumeClaimTemplates … field is immutable
Ready=False
currentVersion still 0.1.10 (last successful)
STS pvc=1Gi image=:0.1.10
Helm: rev 1 deployed 0.1.10; rev 2 failed 0.1.11; later pending-upgrade retries
NO "Rollback to N" revision
team-a / team-b helm history and pod UIDs unchanged
```

**OBSERVED.** `WithFailureRollbacks(false)` holds: unlike wrapper E11 there
is no rollback revision. Controller retries the failed upgrade (history
capped at 5). Server dry-run of the immutable STS **succeeded**; the live
upgrade failed (**OBSERVED**; dry-run is not a perfect apply oracle).

**PASS.**

### H6 — admission

All rejected by the API server (no webhook):

| Probe | Result |
| --- | --- |
| `upgradeStrategy: Sometimes` | `Unsupported value … Automatic, Hold` |
| `spec.reeplicaCount: 99` | `strict decoding error: unknown field "spec.reeplicaCount"` |
| `spec.gateway.image.tag` | `unknown field "spec.gateway"` |
| `databaseMode: postgresql` without secret | CEL: `externalDbSecretName is required when databaseMode is postgresql` |
| patch sqlite → postgresql | CEL: `databaseMode is immutable` |
| `version: "9.9.9"` | `supported values: "0.1.10", "0.1.11"` |

**PASS.** **OBSERVED.**

### H7 — delete team-a CR

Finalizer `gateway.openshell.ai/uninstall-release`. Helm list empty.
ClusterRole `openshell-node-reader-team-a` gone. STS/Service/ConfigMap gone.

**Remained:**

```text
secret/openshell-credential-storage-key-encryption-key  helm.sh/resource-policy=keep
secret/openshell-jwt-keys
secret/openshell-server-tls
secret/openshell-client-tls
pvc/openshell-data-openshell-0
serviceaccount/openshell-certgen   # leftover hook SA (still present 3m later)
serviceaccount/default
```

**PASS.** KEK keep is **chart** `resource-policy`, honored by Helm uninstall
(**SOURCE** helm-operator-plugins uses Helm uninstall; **OBSERVED** keep).
JWT/TLS survive because certgen creates them outside the Helm manifest
(**INFERRED** from wrapper E6 + this run).

### H8 — Helm revision idle (team-b, Held, no spec change)

Start 14:58:30 rev **2** deployed `openshell-0.1.10`. Samples 14:59:44,
15:00:45, 15:01:45: still rev **2**. Logs: server dry-run only
(`preparing upgrade` / `dry run for openshell`) for team-b; no
`creating upgraded release`. End 15:01:45 `H8_END_REV=2`. **OBSERVED.**

team-c (not idle) retried failed upgrades; Helm history showed revisions
1 (deployed 0.1.10) plus 13–16 failed 0.1.11 — **no Rollback** lines.
`MaxHistory=5` pruned intermediate failed revs (2–12 gone). **OBSERVED.**

**PASS.**

### Collision — two CRs in `team-collide`

`gw-a` and `gw-b`, both Automatic SQLite, operator default already 0.1.11
(first install → 0.1.11, no backup gate). Both Ready.

**Unique:** STS/Service/ConfigMap/SA, KEK `gw-*-credential-storage-key-encryption-key`,
JWT `gw-*-jwt-keys`, ClusterRole `gw-*-node-reader-team-collide`, Helm
release names.

**Shared (chart defaults, not prefixed):** `secret/openshell-server-tls`,
`secret/openshell-client-tls`. **OBSERVED.** We set `fullnameOverride` to
the CR name and did **not** change the chart. Same R5 finding as wrapper E7a.

**PASS** as a collision check (workloads ran; TLS names still collide).

## SIMULATED / INFERRED

- **SIMULATED:** `0.1.11` “requires backup”. Real 0.1.10→0.1.11 has no
  schema migration (**SOURCE** wrapper ANALYSIS / v0.1.11 notes).
- **INFERRED:** JWT/TLS survive uninstall because they are certgen-owned.
- **INFERRED:** `bind`/`escalate` remain required for any operator that
  applies this chart’s ClusterRole as-is.
- **INFERRED:** N-reconciler + `WithSelector` is not a clean in-process
  Hold (see step 5).

## What surprised us

1. Per-CR Hold actually held across an operator default bump, with **zero**
   pod restarts — the wrapper’s strongest negative result (E5) reverses
   with ~150 lines of policy + two embedded charts.
2. Shared TLS Secret names did **not** fail the second gateway; certgen
   appears idempotent when Secrets exist. Collision is still a correctness
   hazard (two gateways, one cert pair), not an install error.
3. Server-side dry-run did **not** catch the immutable PVC resize; only the
   live upgrade did. Failed revision is recorded; we correctly skipped
   rollback.
4. Ready-from-STS is cheap and matches what operators actually want; Helm
   `Deployed` was the wrapper’s status lie (E10).
5. First install after the operator default moved to 0.1.11 skipped the
   backup gate (empty current). That is the intended policy and would
   surprise anyone who thought “0.1.11 always needs approval”.

## Left running

kind cluster `hybrid-spike` and the operator Deployment
(`DEFAULT_CHART_VERSION=0.1.11`) were left running. `helm-wrapper-poc`
cluster was not touched. Tear down with:

```bash
kind delete cluster --name hybrid-spike
```

## Manager review findings (not fixed in the spike)

These come from reading `internal/controller/policy.go` and
`openshellgateway_controller.go`. They are design gaps a production
controller must close. None were exercised by H1-H8.

1. **The gate is keyed on the target version, not the upgrade path.**
   `DecideVersion` checks `RequiresBackupApproval[target]` only. If 0.1.11
   migrates and 0.1.12 does not, a gateway jumping 0.1.10 -> 0.1.12 skips the
   gate. Production needs an ordered version list and must gate when *any*
   migrating version lies between current and target. **SOURCE**
2. **Downgrades are not blocked.** `spec.version` is an enum of embedded
   versions, so setting `0.1.10` on a gateway already on a migrated 0.1.11
   is accepted and applied, which is the same failure as the wrapper
   auto-rollback, just triggered by a user edit. Needs a no-downgrade rule
   (CEL transition rule or reconciler refusal). **SOURCE / INFERRED**
3. **`currentVersion` is read from status first** (controller L98), with the
   Helm release (`helm.go` L36-L47) as a fallback. Status is not a durable
   source of truth (it can be lost on backup/restore or CR recreation). The
   deployed Helm release chart version should be authoritative. **SOURCE**
4. **The CRD version enum changes every operator release.** That is fine
   under OLM (CRD ships with the bundle) but means plain-Helm xKS users of
   the operator must upgrade the CRD with it. **INFERRED**
5. **Shared TLS Secret names** (`openshell-server-tls`,
   `openshell-client-tls`) for two gateways in one namespace are a chart
   issue; every approach that reuses the chart inherits it until the chart
   names them per release. **OBSERVED** (collision check)
