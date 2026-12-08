# Experiments log

Cluster: kind `helm-wrapper-poc` (Kubernetes v1.37.0).
Operator namespace: `openshell-helm-operator-system`.
Kube context: `kind-helm-wrapper-poc`.
Evidence directory used during the run: `/tmp/poc-logs` (not committed).

Secret *values* are omitted. Integrity is reported as a 16-hex SHA-256 of the
sorted `data` map and the Secret UID prefix.

## 0. Tooling and cluster bring-up

```text
helm version          # v3.22.2
operator-sdk version  # v1.42.3 commit 2016cae87253bef07444dd47c463bdbb27c44c48
kind version          # v0.33.0
kubectl version       # v1.36.5
```

```bash
kind create cluster --name helm-wrapper-poc
docker build -t openshell-helm-operator:0.1.10 -f Dockerfile .
kind load docker-image openshell-helm-operator:0.1.10 --name helm-wrapper-poc
curl -sL -o /tmp/poc-logs/sandbox.yaml \
  https://github.com/kubernetes-sigs/agent-sandbox/releases/latest/download/sandbox.yaml
kubectl apply -f /tmp/poc-logs/sandbox.yaml
# CRD sandboxes.agents.x-k8s.io v1beta1 created; controller 1/1 Running
make deploy IMG=openshell-helm-operator:0.1.10
kubectl -n openshell-helm-operator-system wait --for=condition=Available deploy --all
```

Operator log on start (trimmed):

```text
{"logger":"cmd","msg":"Version","helm-operator":"v1.42.3","commit":"2016cae87253bef07444dd47c463bdbb27c44c48"}
{"logger":"helm.controller","msg":"Watching resource","apiVersion":"operator.openshell.ai/v1alpha1","kind":"OpenShellGateway","reconcilePeriod":"1m0s"}
{"logger":"helm.controller","msg":"Watching resource","apiVersion":"operator.openshell.ai/v1alpha1","kind":"OpenShellConsole","reconcilePeriod":"1m0s"}
```

StorageClass present: `standard (default)` `rancher.io/local-path`.

RHOAI dry-run (not applied to the cluster):

```bash
helm template openshell helm-charts/openshell -n openshell-team \
  --values config/samples/rhoai-gateway-values.yaml
# FAIL: Agent Sandbox is required but neither agents.x-k8s.io/v1beta1 nor v1alpha1 is served

helm template openshell helm-charts/openshell -n openshell-team \
  --values config/samples/rhoai-gateway-values.yaml \
  --api-versions agents.x-k8s.io/v1alpha1 --api-versions route.openshift.io/v1
# OK: Deployment/openshell, Route/openshell, Job/openshell-certgen,
#     ClusterRole/openshell-node-reader-openshell-team
```

Console RHOAI template with the same `--api-versions route.openshift.io/v1`
rendered `Deployment/openshell-dashboard` and `Route/openshell-dashboard`.

## E1 — install SQLite OpenShellGateway

```bash
kubectl create namespace openshell
kubectl apply -n openshell -f config/samples/operator_v1alpha1_openshellgateway.yaml
```

~7s later certgen Job had Completed and TLS/JWT Secrets existed. ~12s later:

```text
pod/openshell-0               1/1  Running   quay.io/ai-openshell/gateway:0.1.10
statefulset.apps/openshell    1/1
service/openshell             ClusterIP 8080/TCP,9090/TCP
secret/openshell-credential-storage-key-encryption-key  helm.sh/resource-policy=keep
pvc/openshell-data-openshell-0  Bound  1Gi  standard
clusterrole/openshell-node-reader-openshell
```

CR status (manifest omitted):

```text
Initialized=True
Deployed=True reason=InstallSuccessful   # then quickly UpgradeSuccessful
deployedRelease.name=openshell
```

Finalizers: `helm.sdk.operatorframework.io/uninstall-release`.

Operator:

```text
{"msg":"Installed release","namespace":"openshell","name":"openshell","release":"openshell"}
{"msg":"Upgraded release","namespace":"openshell","name":"openshell","release":"openshell","force":false}  # repeats ~5s
```

Helm history (excerpt): revision 1 install, then upgrades every ~5s,
`CHART=openshell-0.1.10`, `APP VERSION=0.1.10`. Helm list showed
`pending-upgrade` interleaved with `deployed`.

Secret hashes (stable across E1–E5 until delete/recreate in E6):

```text
KEK        sha256=ba832b510620e493  uid=4f2179b8
jwt-keys   sha256=b8240c4a940ca763  uid=09588058
server-tls sha256=497619e42d9fa544  uid=ae068653
client-tls sha256=6f6198111358e958  uid=6b1fb17e
```

**PASS.** Gateway Ready. Hooks ran. Status is Helm-lifecycle only. Unintended
upgrade loop **OBSERVED**.

## E2 — spec change

```bash
kubectl -n openshell patch openshellgateway openshell --type merge -p \
  '{"spec":{"resources":{"requests":{"cpu":"50m","memory":"128Mi"},"limits":{"cpu":"500m","memory":"256Mi"}}}}'
```

```text
sts/openshell  cpu_req=50m mem_lim=256Mi generation=2
pod/openshell-0 new uid=0b421fb7… start=2026-12-08T13:47:57Z  (rolled)
Deployed.reason=UpgradeSuccessful
KEK/JWT/TLS hashes unchanged
```

Operator also logged a conflict while patching CR status during the upgrade
loop: `the object has been modified; please apply your changes to the latest
version`.

**PASS.**

## E3 — invalid spec and unknown fields

```bash
kubectl create ns e3-invalid
# fail(): workload.kind=deployment without server.externalDbSecret
kubectl apply -f - <<'EOF'
apiVersion: operator.openshell.ai/v1alpha1
kind: OpenShellGateway
metadata: {name: bad-deploy, namespace: e3-invalid}
spec:
  workload: {kind: deployment}
  agentSandbox: {preflight: {enabled: true}}
EOF
# typo field
kubectl apply -f - <<'EOF'
apiVersion: operator.openshell.ai/v1alpha1
kind: OpenShellGateway
metadata: {name: typo, namespace: e3-invalid}
spec:
  replicaCount: 1
  reeplicaCount: 99
  agentSandbox: {preflight: {enabled: true}}
  workload: {kind: statefulset}
EOF
# schema-ish: replicaCount as string
kubectl apply -f - <<'EOF'
apiVersion: operator.openshell.ai/v1alpha1
kind: OpenShellGateway
metadata: {name: schema-bad, namespace: e3-invalid}
spec:
  replicaCount: "not-a-number"
EOF
```

`bad-deploy` **admitted**. Status:

```text
Initialized True
ReleaseFailed True InstallError
  failed to install release: execution error at (openshell/templates/supervisor.yaml:1:4):
  workload.kind=deployment requires server.externalDbSecret; use workload.kind=statefulset
  for the default SQLite database.
```

Hot-retried by the reconciler (error log every second) until deleted.

`typo` **admitted** with both `replicaCount` and `reeplicaCount` in spec.
Installed successfully (`Deployed/InstallSuccessful`). Typo ignored.

`schema-bad` **admitted** (`openshellgateway.operator.openshell.ai/schema-bad created`).
No validating webhook. Deleted before a stable status snapshot; leftover
ClusterRole `schema-bad-openshell-node-reader-e3-invalid` remained until
cluster teardown (**OBSERVED**).

**PASS** as a demonstration that validation is chart-time, not admission-time.

## E4 — drift

```bash
kubectl -n openshell scale sts openshell --replicas=2   # immediately replicas=2
kubectl -n openshell delete svc openshell
# wait 15s
kubectl -n openshell get sts openshell   # replicas=1 ready=1
kubectl -n openshell get svc openshell   # recreated, new ClusterIP 10.96.206.245
kubectl -n openshell delete cm openshell-config
# wait 10s — ConfigMap recreated, new UID
```

Revert happened via the existing `Upgraded release` loop, not an isolated
`Reconciled release` log line. E9b repeats these mutations after
`dryRunOption: server` stopped the loop; restoration is then
`Reconciled release` with Helm revision unchanged.

**PASS.**

## E5 — operator-driven gateway upgrade 0.1.10 → 0.1.11

Before:

```text
helm history openshell -n openshell  → CHART openshell-0.1.10
sts image=quay.io/ai-openshell/gateway:0.1.10
pod uid=0b421fb7… start=2026-12-08T13:47:57Z
```

Hold attempt on the primary CR:

```bash
kubectl -n openshell annotate openshellgateway openshell \
  helm.sdk.operatorframework.io/pause=true \
  helm.sdk.operatorframework.io/upgrade-force=false \
  operator-sdk.helm.pause=true \
  helm.sh/upgrade-policy=hold \
  --overwrite
```

Swap vendored chart, build, deploy (working tree restored to 0.1.10 afterwards):

```bash
tar -xzf /tmp/openshell-charts/openshell-0.1.11.tgz -C /tmp
rm -rf helm-charts/openshell && cp -a /tmp/openshell/openshell helm-charts/openshell
docker build -t openshell-helm-operator:0.1.11 -f Dockerfile .
kind load docker-image openshell-helm-operator:0.1.11 --name helm-wrapper-poc
make deploy IMG=openshell-helm-operator:0.1.11
```

After leader election (~28s):

```text
helm history openshell     CHART openshell-0.1.11  (also e3-invalid/typo)
sts/openshell image=quay.io/ai-openshell/gateway:0.1.11
pod/openshell-0 uid=23e5cc82… start=2026-12-08T13:49:38Z ready=true
pause annotation still true
KEK/JWT/TLS hashes and UIDs unchanged
certgen Job ran (pre-upgrade hook)
```

Both CRs upgraded. No annotation held a CR at 0.1.10.

v0.1.11 release notes do not describe a SQL/schema migration; E5 did not
exercise a backup gate. **INFERRED** for a future migrating release: helm-operator
would still call `UpgradeRelease` immediately.

**PASS** (upgrade happened; Hold absent).

## E6 — delete and recreate

```bash
kubectl -n openshell get openshellgateway openshell \
  -o jsonpath='{.metadata.finalizers}'
# ["helm.sdk.operatorframework.io/uninstall-release"]
kubectl -n openshell delete openshellgateway openshell --wait=true --timeout=120s
```

Removed: StatefulSet, Pod, Services, ConfigMap `openshell-config`, Roles,
RoleBindings, NetworkPolicy, Helm release Secrets, ClusterRole/Binding
`openshell-node-reader-openshell`. `helm list -n openshell` empty.

Survived:

```text
secret/openshell-credential-storage-key-encryption-key  (keep)
secret/openshell-jwt-keys
secret/openshell-server-tls
secret/openshell-client-tls
pvc/openshell-data-openshell-0
pvc/openshell-data-openshell-1   # leftover from E4 scale-to-2
serviceaccount/default
```

Recreate:

```bash
kubectl apply -n openshell -f config/samples/operator_v1alpha1_openshellgateway.yaml
```

```text
KEK hash ba832b510620e493 uid 4f2179b8-babc-4d9d-ab20-cfb1ddcf8f51  # identical
jwt/tls hashes identical
pod/openshell-0 1/1 Running
helm revision 3 chart openshell-0.1.11   # operator image still 0.1.11
pvc/openshell-data-openshell-0 rebound to the same PV
```

**PASS.**

## E7 — two CRs / cluster-scoped names

### E7a. Two CRs, different names, same namespace

```bash
kubectl create ns e7-same
# OpenShellGateway/gw-a and gw-b, default fullname
```

```text
clusterrole/gw-a-openshell-node-reader-e7-same
clusterrole/gw-b-openshell-node-reader-e7-same
sts/gw-a-openshell 1/1
sts/gw-b-openshell 1/1
# TLS Secrets are NOT prefixed:
secret/openshell-client-tls
secret/openshell-server-tls     # shared by both CRs in the namespace
```

ClusterRoles unique. Default `server.tls.*SecretName` values collide.

### E7b. Two CRs, `fullnameOverride: openshell`, same namespace

```bash
kubectl create ns e7-collide
# OpenShellGateway/first and /second, spec.fullnameOverride=openshell
```

`second` installed. `first` `ReleaseFailed/InstallError`:

```text
failed pre-install: serviceaccounts "openshell-certgen" already exists
# then
Unable to continue with install: NetworkPolicy "openshell-sandbox-ssh"
  exists and cannot be imported into the current release:
  key "meta.helm.sh/release-name" must equal "first": current value is "second"
# also ClusterRole openshell-node-reader-e7-collide already exists
```

### E7c. One CR per namespace

ClusterRoles observed concurrently:

```text
openshell-node-reader-openshell
typo-openshell-node-reader-e3-invalid
gw-a-openshell-node-reader-e7-same
gw-b-openshell-node-reader-e7-same
openshell-node-reader-e7-collide
```

Name includes release namespace, so one-CR-per-namespace does not collide on
the ClusterRole. **OBSERVED.**

**PASS.**

## E8 — console ordering

### Before gateway Service / TLS

```bash
kubectl create ns e8-before
kubectl -n e8-before create secret generic console-oidc \
  --from-literal=client-secret=dev-client-secret \
  --from-literal=cookie-secret=abcdefghijklmnopqrstuvwxyz123456
kubectl apply -f config/samples-style OpenShellConsole with gateway.preflight.enabled=true
```

```text
ReleaseFailed True InstallError
  execution error at (console/templates/gateway-preflight.yaml:5:4):
  gateway Service openshell not found in namespace e8-before
```

No objects created. Wrapper did not wait on `OpenShellGateway` or TLS Secret;
the *chart* looked up a Service.

### After gateway exists (`openshell` namespace)

```bash
kubectl apply -n openshell -f config/samples/operator_v1alpha1_openshellconsole.yaml
```

Console **did** install (`Deployed/InstallSuccessful`, Service
`openshell-console`, Deployment created) because Service `openshell` existed.
Subsequent `Sync()` dry-run `lookup` failed:

```text
Irreconcilable True ReconcileError
  failed to get candidate release: ... gateway Service openshell not found
```

(The Service *was* present; client dry-run `lookup` returns empty —
same class of bug as E1's upgrade loop.)

Pod `openshell-console` went `1/2 CrashLoopBackOff` (oauth2-proxy against
`https://example.invalid`). Expected for throwaway OIDC. TLS CA Secret
`openshell-client-tls` was present; the wrapper never checked it.

**PASS** as a demonstration that dependency is chart `lookup` of a Service,
not a CR owner reference, and is broken in helm-operator dry-run.

## Capture commands for the report

```bash
kubectl get openshellgateways -A -o yaml
kubectl -n openshell-helm-operator-system logs deploy/openshell-helm-operator-controller-manager
helm history openshell -n openshell
kubectl get clusterrole | rg node-reader
```

## E9 — `dryRunOption: server` (committed baseline)

Operator image already running was `openshell-helm-operator:0.1.11` with
chart 0.1.11 vendored (E5). Set `dryRunOption: server` on both watches,
rebuilt the same tag, `kind load`, `make deploy`, `rollout restart` (same
tag does not roll pods by itself).

```bash
# watches.yaml: dryRunOption: server on OpenShellGateway and OpenShellConsole
make docker-build IMG=openshell-helm-operator:0.1.11
kind load docker-image openshell-helm-operator:0.1.11 --name helm-wrapper-poc
make deploy IMG=openshell-helm-operator:0.1.11
kubectl -n openshell-helm-operator-system rollout restart deploy/openshell-helm-operator-controller-manager
```

### E9a. Helm history for 3 minutes

```text
E9a start 13:55:32  helm rev 32 deployed openshell-0.1.11
sample 1 13:55:52  rev 32  Reconciled release openshell / openshell-console
sample 4 13:56:52  rev 32  Reconciled release (period ~1m)
sample 9 13:58:33  rev 32
E9a end 13:58:33
```

No `Upgraded release`. Revision unchanged.

**PASS.** Loop stopped.

### E9b. Drift without the upgrade loop

```text
scale sts openshell --replicas=2
  t+5s replicas=1 helm_rev=32   # Reconciled release 13:58:50
delete svc openshell            # uid 0c734558… gone
  t+60s Service RECREATED uid=1310b011… helm_rev=32
delete cm openshell-config      # uid 59540066… gone
  t+50s ConfigMap RECREATED uid=0fda3a23… helm_rev=32
```

STS reverted on the dependent-resource watch (~5s). Service/ConfigMap waited
until the next 1m reconcile. Operator log: `Reconciled release` only. No new
Helm revision.

**PASS.** E4 restoration is `ReconcileRelease`, not `UpgradeRelease`.

### E9c. Console `Irreconcilable`

`OpenShellConsole/openshell-console` already had `gateway.preflight.enabled=true`.

```text
Initialized=True
Deployed=True reason=InstallSuccessful
# no Irreconcilable condition
helm history openshell-console  revision 1 deployed console-0.1.5
pod/openshell-console-…  1/2 CrashLoopBackOff   # expected (example.invalid OIDC)
```

**PASS.** E8's `Irreconcilable` was client dry-run `lookup` of the Service.

## E10 — nonexistent gateway image tag

```bash
kubectl -n openshell patch openshellgateway.operator.openshell.ai/openshell --type merge -p   '{"spec":{"gateway":{"image":{"tag":"does-not-exist"}}}}'
# wait 2 minutes, then
kubectl -n openshell patch openshellgateway.operator.openshell.ai/openshell --type json -p   '[{"op":"remove","path":"/spec/gateway/image"}]'
```

```text
before  image=quay.io/ai-openshell/gateway:0.1.11  Deployed=True/UpgradeSuccessful  helm rev 32
t+10s   helm STATUS=pending-upgrade REVISION=33  "Preparing upgrade"
        pod/openshell-0 still 0.1.11 Ready
t+120s  still pending-upgrade 33; CR still Deployed=True/UpgradeSuccessful
        job/openshell-certgen Running 0/1
        pod/openshell-certgen-… ImagePullBackOff
          image=quay.io/ai-openshell/gateway:does-not-exist
          ErrImagePull: not found
```

Helm waits on the pre-upgrade certgen **hook** (default hook wait) even though
helm-operator never sets release-level `--wait`. The STS therefore never rolled
to the bad tag during the 2-minute window. Status stayed `Deployed=True` from
the previous successful upgrade.

Cleanup (not part of the 2-minute snapshot): deleting the pending Helm secret
unstuck the operator; it then `InstallRelease`'d revision 1. STS template
returned to `:0.1.11` but `openshell-0` kept `does-not-exist` until the pod
was deleted. In that window:

```text
Deployed=True reason=InstallSuccessful
helm STATUS=deployed REVISION=1
pod/openshell-0  ImagePullBackOff  image=…:does-not-exist
```

**PASS.** `Deployed` is Helm-lifecycle, not Ready. Reverted; gateway restored
to `0.1.11` Ready before E11.

## E11 — immutable StatefulSet field (failed upgrade + rollback)

```bash
kubectl -n openshell patch openshellgateway.operator.openshell.ai/openshell --type merge -p   '{"spec":{"server":{"dataStorageSize":"2Gi"}}}'
```

```text
t+5s  rev 2 failed
      Upgrade "openshell" failed: cannot patch "openshell" with kind StatefulSet:
      spec.volumeClaimTemplates … field is immutable
t+10s rev 3 deployed  "Rollback to 1"
      rev 4 pending-upgrade
      ReleaseFailed=True UpgradeError  "upgrade failed; rollback required"
      Deployed=True InstallSuccessful  (never cleared)
      pvc_size=1Gi ready=1
t+90s ~2 revisions / 5s (failed upgrade + rollback); helm history ~rev 37
operator: "Release failed" … error="upgrade failed; rollback required"
          reconcile.go:329  every ~5s  (controller-runtime retry, no backoff long enough to stop)
```

```bash
kubectl -n openshell patch openshellgateway.operator.openshell.ai/openshell --type json -p   '[{"op":"remove","path":"/spec/server/dataStorageSize"}]'
```

```text
revert t+10s  rev 39 deployed "Rollback to 37"
              ReleaseFailed cleared; Deployed=True/UpgradeSuccessful
              pod/openshell-0 1/1 Running
```

**PASS.** Rollback revision is created; CR retries until the spec is fixed.
This apply-time failure never rolled the gateway image; the migrating-release
risk is SOURCE (`RollBack` + downstream README) plus this observed loop.

## Left running

kind cluster `helm-wrapper-poc` and the 0.1.11 operator Deployment (chart
0.1.11 in the image, `dryRunOption: server`) were left running. Git still
vendors chart 0.1.10. Gateway + console CRs remain in several namespaces.
Tear down with:

```bash
kind delete cluster --name helm-wrapper-poc
```
