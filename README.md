# openshell-helm-operator

PoC Operator SDK Helm wrapper around the upstream OpenShell gateway chart
(`oci://quay.io/ai-openshell/charts/openshell`) and the console chart
(`oci://quay.io/ai-openshell/charts/console`).

- Bundled gateway chart in git: **0.1.10**. Kind experiments after E5/E9 run an
  operator image that vendors **0.1.11**. Console chart: **0.1.5**.
- `watches.yaml` sets `dryRunOption: server` so Helm `lookup` (KEK reuse,
  console gateway Service preflight) sees live cluster objects during the
  upgrade-needed dry-run. Client dry-run caused a perpetual upgrade loop
  (E1) and a false `Irreconcilable` on the console (E8); see E9.
- Analysis: [docs/ANALYSIS.md](docs/ANALYSIS.md)
- Experiment log: [docs/EXPERIMENTS.md](docs/EXPERIMENTS.md)

```bash
make docker-build IMG=openshell-helm-operator:0.1.10
kind create cluster --name helm-wrapper-poc
kind load docker-image openshell-helm-operator:0.1.10 --name helm-wrapper-poc
make deploy IMG=openshell-helm-operator:0.1.10
kubectl apply -n openshell -f config/samples/operator_v1alpha1_openshellgateway.yaml
```
