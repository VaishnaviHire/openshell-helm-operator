# openshell-hybrid-operator (throwaway spike)

Hybrid Go controller: typed `OpenShellGateway` CR +
`helm-operator-plugins` Helm client, rendering vendored upstream OpenShell
gateway charts 0.1.10 and 0.1.11.

See [docs/SPIKE.md](docs/SPIKE.md) for the experiment log, route decision
(why not stock `pkg/reconciler`), and results vs the Helm-wrapper PoC.

Do not use this as a product. Branch `hybrid-spike` only.
