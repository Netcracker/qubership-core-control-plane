# httproute-from-code

An APM package that generates Kubernetes Gateway API `HTTPRoute` CRs directly
from Go or Java route-registration code, so code-defined routes are reflected in
the Istio cluster configuration.

## Install

```sh
apm install Netcracker/qubership-core-control-plane/agent-packages/httproute-from-code --target claude
```

This deploys the package's primitives into the consuming repo
(`.claude/skills/`, `.claude/rules/`, and the merged `CLAUDE.md`). Re-run it to
pick up a new version.

## What you get

- The [`SKILL.md`](.apm/skills/httproute-from-code/SKILL.md) — how to detect
  route definitions in Go/Java, reduce them to `PathPrefix` roots, and emit one
  HTTPRoute per gateway group (public routes on public-gateway, private-gateway,
  and internal-gateway-service; private and internal routes stay off
  public-gateway until access is checked) plus one per Mesh/Facade group.
  A group with more than 16 output rules is split into `<name>-1`, `<name>-2`,
  and so on.
- The shared `rules[]` ordering procedure lives in its own package,
  [`path-specificity-sorting`](../path-specificity-sorting) (declared as a
  dependency), referenced as a sibling skill once installed.
- An instruction that fires when you work on Go/Java route-registration code,
  steering the agent to the skill.

## Usage

The instruction triggers the skill whenever you ask the agent to generate
HTTPRoutes from source code. You can also invoke the skill by name against a file
or directory, e.g. "run httproute-from-code on internal/routes".

It scans the Go/Java files, extracts the route registrations, reduces them to
minimal `PathPrefix` roots, and groups them. Public routes are registered on
`public-gateway`, `private-gateway`, and `internal-gateway-service`. Private and
Internal routes stay on `private-gateway` and `internal-gateway-service` until
`publicGatewayAccess` is `clear` and no in-chart ALLOW matches (see
[`docs/istio/allowed-and-forbidden-routes.md`](../../docs/istio/allowed-and-forbidden-routes.md)).
It sorts rules by path specificity and writes HTTPRoute CRs to
`helm-templates/<service>/templates/source-code-httproutes.yaml`. Code-registered
forbidden routes (`Forbidden: true` / `allowed: false`) are the legacy 404 copies.
They are never emitted; they are recorded in the report for
[`public-gateway-authz-policy`](../public-gateway-authz-policy). Pass
`backendRefName` / `backendRefPort` / `routeLabels` to keep the generated
routes consistent with the declarative and Maven-plugin output.
