---
name: core-mesh-crs-to-istio
description: >
  Convert Qubership Cloud-Core Mesh CRs in a Helm chart (FacadeService, Gateway,
  RouteConfiguration, TlsDef, StatefulSession, LoadBalance, HttpFilters) to Istio
  Ambient Mesh resources (Gateway API Gateway + HTTPRoute, DestinationRule,
  ServiceEntry, TrafficExtension), keeping the chart deployable on both mesh types.
  Use when asked to migrate, convert, or transform mesh CRs in a Helm chart to Istio,
  or as a sub-skill of core-mesh-to-istio-migration.
---

# Qubership Cloud Core Mesh CRs → Istio Ambient Mesh — Helm Transformer

## Overview

This skill transforms Helm chart templates from the homegrown **Cloud Core Mesh** model to
**Istio Ambient Mesh** in a single pass over the chart:

| Source CR | Output |
|---|---|
| `Gateway` (`spec.type: ingress` / `egress`) | Istio `Gateway` (gatewayClassName: istio) + HTTPRoute parents |
| `Gateway` (`spec.type: mesh`) | omitted — routes become east-west `HTTPRoute` (parents are Services) |
| `FacadeService` | not rendered under Istio (Core guard only). The chart's own Service is renamed to `{{ .Values.SERVICE_NAME }}` under Istio; the Deployment keeps `{{ .Values.DEPLOYMENT_RESOURCE_NAME }}` (see [facade-service-mapping.md](facade-service-mapping.md)). Also resolves the mesh gateway name via `spec.gateway` |
| `RouteConfiguration` | `HTTPRoute` per virtualService; rule-level `statefulSession` → `DestinationRule` |
| `RouteConfiguration` on an egress gateway with `https://` / `tlsConfigName` | HTTPRoute Hostname backend + `ServiceEntry` + TLS `DestinationRule` (see [tls-def-mapping.md](tls-def-mapping.md)) |
| `TlsDef` | `Secret` (CA / client cert) referenced by `DestinationRule.credentialName`; `kubernetes.io/tls` when it carries a client cert |
| `StatefulSession` (standalone) | `DestinationRule` with `consistentHash.httpCookie` |
| `LoadBalance` | `DestinationRule` with `consistentHash.*` |
| `HttpFilters` + `RouteConfiguration` rules with `luaFilter` | `TrafficExtension` (requires Istio ≥ 1.30) |

Source CRs appear as `core.netcracker.com/v1` `Mesh` (with `subKind`) or as legacy
`nc.core.mesh/v2` / `nc.core.mesh/v3` documents.

The transformation keeps charts deployable to **both mesh types** simultaneously by wrapping
old resources in `{{- if eq .Values.SERVICE_MESH_TYPE "Core" }}` and new Istio resources in
`{{- if eq .Values.SERVICE_MESH_TYPE "Istio" }}`. Dataplane is **ambient only**.

---

## Contract

### Inputs

| Input | Type | Required | Notes |
|---|---|---|---|
| `chartPath` | path | yes | Chart or templates folder to transform |
| `interactive` | bool | no | `true` only when a user invokes the skill directly in their own session; orchestrators and sub-agent wrappers pass `false` |
| `resolutions` | map `<unresolved id>: <answer>` | no | Answers to a previous run's `unresolved:` entries |
| `reconcileParents` | bool | no | `true` rewrites only `spec.parentRefs` on an existing generated HTTPRoute and leaves consumer edits to rules, filters, and labels in place. Default `false` |

With `interactive: false` (the default for orchestrated and sub-agent runs),
never ask the user: every blocking question becomes an `unresolved:` entry.
Skip only the work that depends on the answer, continue with everything else,
and set `status: partial` when writing the final report. With
`interactive: true`, ask blocking questions in chat and wait for the answer. A
sub-agent has no user channel — its questions die in its transcript — so a
delegated run must always be `interactive: false`.

### Outputs

In addition to the chat Output Summary, write a machine-readable report to
`.mesh-migration/reports/core-mesh-crs-to-istio.yaml` (create the directory, and ensure
`.mesh-migration/` is listed in the repo's `.gitignore` — reports are working
files, never committed). In an orchestrated run the orchestrator creates the
directory and the `.gitignore` entry, and this skill writes only the report. In a
direct run it does both itself, which is the one edit it makes outside
`chartPath`:

```yaml
reportSchema: 1
skill: core-mesh-crs-to-istio
chartPath: <chartPath>     # required — consumers must match this before reusing the report
status: complete            # complete | partial (unresolved items block part of the output)
generatedAt: <ISO-8601>
filesModified: [<paths>]
filesGenerated: [<paths>]
resources:
  facadeService: <N>
  gatewayIngressEgress: <N>
  gatewayMesh: <N>
  routeConfiguration: <N>
  statefulSession: <N>
  loadBalance: <N>
  luaFilters: <N>
  tlsDef: <N>
  serviceEntry: <N>
  skipped: <N>
backendRef:
  name: <value or null>
  port: <value or null>
  unresolvedReason: <string or null>
labels:
  values: <map or null>
  unresolvedReason: <string or null>
accessControl:                     # always present, including when every list is empty
  collected: true                  # false or absent means collection did not finish — not an empty inventory
  chartPath: <chartPath>
  # `from` is always a plain path (never a regex): the prefix/path value, or the reduced PathPrefix
  # root of a regExp. `matchType` is prefix | reduced-regexp. Do not record an exact-match type.
  legacyPublic:                    # routes reachable from the public gateway
    - from: <path>
      matchType: <prefix|reduced-regexp>
      cr: <RouteConfiguration/Mesh CR name>
      gateways: [<source spec.gateways>]
  forbidden:                       # allowed:false rules — see route-configuration-mapping.md. Public and non-border sources omit the HTTPRoute rule; a private or internal source still emits it
    - from: <path>
      matchType: <prefix|reduced-regexp>
      cr: <CR name>
      gateways: [<source spec.gateways>]
      methods: [<HTTP methods>]    # present only when a :method header matcher was attached
  deny:                            # deny:true rules — never emitted, see route-configuration-mapping.md
    - from: <path>
      matchType: <prefix|reduced-regexp>
      cr: <CR name>
      gateways: [<source spec.gateways>]   # egress and custom gateways stay here; do not retarget them
      methods: [<HTTP methods>]    # present only when a :method header matcher was attached
  regexReductions:                 # every regExp cut, including non-conflicting ones
    - cr: <CR name>
      sourceRule: <virtualService name>#<rule index>
      original: <regExp text>
      replacement: <PathPrefix value>
      conflicts: false             # true only for a too-general root or a same-match behavior conflict
unresolved:                 # empty when status is complete
  - id: gateway/<gateway-name>
    question: "Gateway '<gateway-name>' is referenced in routes but not defined in this chart — ingress or mesh?"
    options: [ingress, mesh]
    default: null
    referencedBy: [<CR names>]
needsReview:
  - <one line per ⚠ MANUAL REVIEW hit>
```

Consumers must ignore unknown report fields. A consumer that sees a
`reportSchema` newer than its own documentation must stop and report a contract
mismatch instead of guessing field meanings.

### Side effects

Modifies only:

- mesh-CR files and their `-istio` siblings, under `chartPath`
- `values.yaml` and `values.schema.json`, under `chartPath`
- the `metadata.name` of the chart's own Service, which becomes mesh-conditional per
  [facade-service-mapping.md](facade-service-mapping.md). No other field of that Service is
  touched, and the Deployment is never touched
- the report file at `.mesh-migration/reports/core-mesh-crs-to-istio.yaml`
- `.gitignore`, to add `.mesh-migration/` if it is not already listed — the only
  permitted edit outside `chartPath`, and only that one line. A direct run makes
  it; an orchestrated run leaves `.gitignore` to the orchestrator

Nothing else. This list is the boundary — if a rule elsewhere appears to ask for
a write not on it, the list wins and the rule is wrong.

---

## Scope — only touch mesh-entity files

This skill operates **exclusively** on the Core Mesh custom resources listed above.
Everything else in the chart must be left byte-for-byte unchanged.

**Only modify a file if it actually contains one of those mesh CR documents**
(detected in Step 1). For such files you may wrap the mesh CR documents in Core
guards and create the `-istio.yaml` sibling — but do not rewrite unrelated
documents in the same file.

**Do NOT touch** (do not edit, wrap, reformat, or generate siblings for):

- Deployments, Services, ConfigMaps, ServiceAccounts, HPAs, PVCs,
  Ingresses, NetworkPolicies, CronJobs, or any other non-mesh kind.
  **Exception:** a `Secret` generated from a `TlsDef` (see
  [tls-def-mapping.md](tls-def-mapping.md)) is in scope; do not edit any other Secret.
  **Exception:** the `metadata.name` of the chart's own Service is made mesh-conditional
  whenever the chart has a FacadeService (see
  [facade-service-mapping.md](facade-service-mapping.md)). Nothing else in that Service is in
  scope.
- `_helpers.tpl` / any `*.tpl` files and the named template helpers
  (`{{- define }}` / `{{- include }}`) they contain. Do **not** trigger on a
  template helper just because it appears in a chart — only the rendered mesh CR
  documents are in scope.
- `Chart.yaml`, `NOTES.txt`, `.helmignore`, CRD definitions, tests, and docs.
- `values.yaml` / `values.schema.json` — the **only** exception, edited solely
  to add the `SERVICE_MESH_TYPE` key per Step 7. Make no other value changes.

If a mesh CR is produced by a template helper (a `{{- include }}` that renders a
mesh CR), do not edit the helper — flag it with `# ⚠ MANUAL REVIEW` and
leave it to the user.

`HttpFilters` entries for `wasmFilters` / `extAuthzFilter` alone (no `luaFilters`)
are out of scope.

This skill never generates an `AuthorizationPolicy`. Legacy `allowed: false` / `deny: true`
rules are recorded in the `accessControl` report block (see [Step 5a](#step-5a--capture-access-control-entries))
for [`public-gateway-authz-policy`](../public-gateway-authz-policy/SKILL.md) to use on request —
writing the public-gateway policy by hand is the recommended path.

---

## Step-by-Step Transformation Procedure

Log each step in chat.

### Step 1 — Discover

Scan the folder once for files containing any Core Mesh CR:

```bash
grep -rl \
  -e 'kind: FacadeService' \
  -e 'kind: Gateway' \
  -e 'kind: Mesh' \
  -e 'kind: RouteConfiguration' \
  -e 'kind: StatefulSession' \
  -e 'kind: LoadBalance' \
  -e 'kind: HttpFilters' \
  -e 'kind: TlsDef' \
  --include="*.yaml" --include="*.yml" \
  <folder>
```

List each discovered file and its contained kinds before proceeding. Do not proceed
with transformation until the full file list is confirmed.

**Scope gate:** the files matched here are the **only** files this skill may
modify (plus `values.yaml` / `values.schema.json` in Step 7, and the own-Service
`metadata.name` per [facade-service-mapping.md](facade-service-mapping.md)). A document is in
scope only if its `apiVersion`/`subKind` identifies a Core Mesh CR:

- `apiVersion: core.netcracker.com/v1`, `kind: Mesh` with a mesh `subKind`, or
- legacy `apiVersion: nc.core.mesh/v2` / `nc.core.mesh/v3` documents, or
- `kind: FacadeService` with `apiVersion: netcracker.com/v1alpha` (the older FacadeService
  API). It is a regular Core Mesh FacadeService and needs no review line.

Matching `kind: Gateway` may catch unrelated kinds — drop false positives (for
example generated Istio output files). Ignore `*.tpl` files and files that only
reference mesh values through helpers; flag helper-rendered mesh CRs for manual
review instead.

### Step 2 — Resolve gateway types (mandatory before generating HTTPRoutes)

**Definition — resolved vs unresolved gateway:**

- **Resolved:** a gateway name is resolved if its type is known. Resolution uses the following priority order (higher wins):

    1. **Well-known platform gateway name** — takes highest priority regardless of any local CR:
        * `"egress-gateway"` → **egress** type
        * `"public-gateway-service"` / `"private-gateway-service"` / `"internal-gateway-service"`
          → **border** type. See [parent-refs-resolution.md](parent-refs-resolution.md) PRIORITY 0.
          Every CR that lists any border name gets all three parents (`public-gateway`,
          `private-gateway`, `internal-gateway-service`) as the same route set. Public is
          deny-by-default, so this exposes nothing. `internal-gateway-service` carries no `port`. Lua and
          other extensions still target the mesh Gateway from discovery, `waypoint` on Cloud
          Core, unaffected by HTTPRoute parents.
    2. **Gateway CR in the scanned chart/folder** — used only if the name is not well-known:
        - `spec.gatewayType: ingress` or `egress` → ingress/egress Gateway
        - `spec.gatewayType: mesh` or absent → mesh (parentRef = Service)
    3. **FacadeService reference** — used only if no Gateway CR and name is not well-known:
        - Appears as `spec.gateway` of a FacadeService → treat as **mesh**
        - FacadeService without `spec.gateway` → resolved gateway = `FacadeService.metadata.name + "-gateway"` (mesh)

- **Unresolved:** a gateway name referenced in any `spec.gateways[]` that the rules above cannot type.

**Checkpoint — do not generate Istio output until this is done:**

1. Collect every gateway name referenced in `spec.gateways[]` across all discovered CRs.
2. Resolve each in this order: well-known platform gateway names (priority 1 above — these are
   **never** unresolved and never asked about), then the `resolutions` input (key `gateway/<name>`),
   then Gateway CRs and FacadeService resources in the **current chart/folder** (strict name match).
3. For every gateway name still **unresolved**:
   - **`interactive: true`:** ask the user explicitly (in your reply): "Gateway '<name>' is referenced in routes but not defined in this chart. Should it be treated as **ingress** (an external entry point; HTTPRoute parentRef = Gateway) or **mesh** (internal service-to-service traffic; HTTPRoute parentRef = Service)? If unsure, answer mesh." Wait for the answer.
   - **`interactive: false`:** do not ask. Skip Istio output for CRs that
     reference only unresolved gateways, record each under `unresolved:` in the
     report (id `gateway/<name>`, options `[ingress, mesh]`), and finish with
     `status: partial`. The caller obtains the answers and delivers them via the
     `resolutions` input. On the follow-up run, manifest generation is limited
     to the previously skipped CRs — already-wrapped originals and
     already-generated `-istio` files must not be produced twice (see the Step
     3 and Step 4 idempotency checks). Access-control collection is not limited
     to those CRs. Read the previous report when its `chartPath` matches and
     `accessControl.collected` is true. Keep every entry whose `cr` is not
     reprocessed in this pass, drop entries for CRs you reprocess, then append
     the entries collected from the skipped CRs. The final report must contain
     candidates from both passes. If a first-pass candidate is missing, set
     `status: failed` and explain it under `needsReview`. If the previous
     report has no `accessControl.collected: true`, do not trust its lists.
     Re-read the already-converted `RouteConfiguration` CRs and collect
     access-control entries only — do not rewrite their Core guards or
     `-istio.yaml` files — so the inventory still covers both passes, then set
     `collected: true`.
   - **Do not infer** gateway type from the gateway name alone.

### Step 3 — Wrap originals in Core condition

**Idempotency check:** a document already enclosed in
`{{- if eq .Values.SERVICE_MESH_TYPE "Core" }}` … `{{- end }}` is left
untouched — never nest a second guard. This matters on a follow-up run with
`resolutions`, where previously processed documents are already wrapped.

A guard the document shares with others counts: one guard around a whole file
leaves every document in it already guarded, and the file is left alone. Do not
split a shared guard into per-document ones — the rendered output is the same and
the rewrite is pure churn.

In the **original files**, wrap each not-yet-guarded mesh CR document with the
Core guard:

```yaml
{{- if eq .Values.SERVICE_MESH_TYPE "Core" }}
apiVersion: core.netcracker.com/v1
kind: Mesh
# ... original content unchanged ...
{{- end }}
```

Legacy declarative files keep their `nc.core.mesh/*` apiVersion inside the guard.
For multi-document YAML files (separated by `---`), this governs how a guard is **added**
to documents that lack one: wrap each not-yet-guarded document individually. It does not
ask you to normalize a file that is already guarded — one shared guard around several
documents leaves each of them enclosed, so the file is left alone.

### Step 4 — Generate Istio files (single pass)

**Idempotency check:** if the `-istio` sibling already exists, add only the
resources it is missing; do not duplicate documents a previous run generated.

An existing HTTPRoute with the same name can still carry the old parent
mapping (only `public-gateway`, only `private-gateway`, or only
`internal-gateway-service`) from a previous skill version. A public
`RouteConfiguration` now expects three parents. Add-missing-only must not treat
that document as finished.

Recompute the expected `parentRefs` from the source CR. If the generated rules,
filters, timeouts, and labels match what this run would emit, replace
`spec.parentRefs` with the expected list. If any of those differ, the file has
consumer edits: leave it unchanged unless `reconcileParents: true`, in which
case rewrite only `spec.parentRefs` and leave rules, filters, labels, and
comments in place. Otherwise add `needsReview`: "HTTPRoute `<name>` still uses
the old parent mapping (`<parents>`). Expected parents are `<expected>`.
Rerun with `reconcileParents: true` to update parents only, or edit the
parents by hand." Do not drop consumer-added rules to force the new parents.

Create a **new file** for each original, with `-istio` before the extension:

```text
templates/gateway.yaml           → templates/gateway-istio.yaml
templates/route-config.yaml      → templates/route-config-istio.yaml
templates/tls-def.yaml           → templates/tls-def-istio.yaml
templates/stateful-session.yaml  → templates/stateful-session-istio.yaml
templates/load-balance.yaml      → templates/load-balance-istio.yaml
templates/http-filters.yaml      → templates/http-filters-istio.yaml
```

Each autogenerated file must be wrapped in the ISTIO guard:

```yaml
{{- if eq .Values.SERVICE_MESH_TYPE "Istio" }}
# ... Istio resources ...
{{- end }}
```

**Do these three things while generating, not afterwards** (they are described in Steps 5, 5a, 6):
resolve the label map ([labels.md](labels.md)) before writing any resource; while processing
`RouteConfiguration` (item 4) collect the backend reference (Step 5) and the `accessControl` entries
(Step 5a).

Process CR kinds in this order, following the mapping reference for each:

1. `Gateway` CRs → [gateway-mapping.md](gateway-mapping.md)
2. `FacadeService` CRs → [facade-service-mapping.md](facade-service-mapping.md)
3. List in chat all resolved gateways: border gateways (widened per PRIORITY 0), mesh gateways,
   and ingress/egress gateways.
4. `RouteConfiguration` CRs → [route-configuration-mapping.md](route-configuration-mapping.md);
   rule-level `statefulSession` → [stateful-session-rule-mapping.md](stateful-session-rule-mapping.md)
   (DestinationRule in the same output file, after the HTTPRoute, `---` separated).
   Egress destinations (`https://`, `tlsConfigName`, FQDN) →
   [tls-def-mapping.md](tls-def-mapping.md) (ServiceEntry, Secret, TLS DestinationRule
   in the same output file, after the HTTPRoute).
5. Sort each HTTPRoute's `rules[]` by path specificity per the shared procedure in
   [path-specificity-sorting](../path-specificity-sorting/SKILL.md)
   (sort on each rule's `match.prefix` / `match.path` value, or the reduced `PathPrefix` value for
   a former `match.regExp` — see `regExp reduction` in
   [route-configuration-mapping.md](route-configuration-mapping.md)). If an HTTPRoute has more
   than **16 rules** (Gateway API CRD limit), split it after sorting into chunks of ≤16 rules in
   the same `-istio.yaml` file named `<name>-1`, `<name>-2`, … with the same `parentRefs` and
   `labels`.
6. Standalone `StatefulSession` → [stateful-session-mapping.md](stateful-session-mapping.md)
7. `LoadBalance` → [load-balance-mapping.md](load-balance-mapping.md)
8. `HttpFilters` + `RouteConfiguration` rules with `luaFilter` →
   [lua-filter-mapping.md](lua-filter-mapping.md). Input is one pair with matching
   gateways; when a chart defines Lua on several gateways, process once per pair.
9. Leftover `TlsDef` CRs that no egress destination consumed → Secret only plus
   `# ⚠ MANUAL REVIEW` per [tls-def-mapping.md](tls-def-mapping.md).

**One DestinationRule per host:** a rule-level `statefulSession` and a standalone
`StatefulSession` / `LoadBalance` CR may target the same `spec.host`, and Istio's
behavior with multiple DestinationRules on one host is merge-order-dependent.
Emit exactly one DestinationRule per host: when several sources define the same
policy, merge; when policies conflict, generate from the standalone CR and add a
`# ⚠ MANUAL REVIEW` comment naming the dropped source and its policy.

### Step 5 — Detect the service backend reference

While processing `RouteConfiguration` CRs, collect the backend reference of the
migrated service so downstream tooling (code-generated HTTPRoutes, Maven plugin)
can reuse the **same** `name` / `port`. This relies on the assumption that **one
migrated chart contains only routes for its own service**.

1. From every `RouteDestination.endpoint` (see
   [route-configuration-mapping.md](route-configuration-mapping.md) →
   "Endpoint to backendRef resolution"), collect the parsed `(name, port)` pairs.
2. Exclude destinations whose `name` is a well-known platform gateway service
   (`public-gateway-service`, `private-gateway-service`, `internal-gateway-service`,
   `egress-gateway`), and exclude **egress external** destinations (Hostname
   backends / `https://` / FQDN hosts from [tls-def-mapping.md](tls-def-mapping.md)).
3. Determine the result:
   - **Exactly one distinct `(name, port)` remains** → that is the detected
     `backendRefName` / `backendRefPort`. Preserve Helm expressions verbatim.
   - **No destinations or more than one distinct backend** → report as
     **unresolved** and explain why (none found / conflicting values listed).

Report the result in the Output Summary. Do not ask the user here — resolution
is the orchestrator's job.

### Step 5a — Capture access-control entries

While processing `RouteConfiguration` CRs (Step 4.4), collect the data that feeds the service's
public-gateway `AuthorizationPolicy` recommendation (see
[`public-gateway-authz-policy`](../public-gateway-authz-policy/SKILL.md)):

1. **`accessControl.legacyPublic[]`** — every **emitted** rule that is not `allowed: false` and
   not `deny: true`, from a CR whose `spec.gateways` includes `public-gateway-service` (a rule
   reachable from the public gateway). Record its plain path (a `regExp` is recorded as its
   reduced `PathPrefix` root with `matchType: reduced-regexp`), source CR name, and `gateways`.
2. **`accessControl.forbidden[]`**, **`accessControl.deny[]`**, and
   **`accessControl.regexReductions[]`** — populated while each rule is processed in
   [route-configuration-mapping.md](route-configuration-mapping.md). Do not re-derive them here.
   Every deny and forbidden entry keeps its source `gateways`. A private or internal
   `allowed: false` rule is still emitted on those gateways; recording it in `forbidden[]` does
   not remove that HTTPRoute rule.
3. Always write `accessControl`, with `collected: true` and `chartPath`, even when every list is
   empty. An omitted block is an unfinished older inventory, not an empty one. On a follow-up
   run, merge both passes as Step 2 describes before setting `collected: true`.

### Step 6 — Capture labels applied to generated resources

Capture the label set applied to generated Istio resources, using
[labels.md](labels.md) as the source of truth.

1. Resolve the final label map for generated resources (including Helm template
   expressions if used), merging common helpers with local overrides.
2. If labels cannot be resolved unambiguously (for example helper indirection),
   mark labels as **unresolved** and include why.
3. Record the result in the Output Summary as `Detected output labels`, and in
   the report under `labels.values` (or `labels.values: null` plus
   `labels.unresolvedReason` when unresolved).

Do not invent missing label values. If uncertain, mark unresolved.

### Step 7 — Update values.yaml

Dual-mesh guards require this Helm value. **Idempotent:** if `SERVICE_MESH_TYPE`
is already present in `values.yaml` with value `Core` (or a Helm expression that
resolves to it) and `values.schema.json` already has the full property entry
below, skip — do not duplicate keys or nest a second copy.

1. Ensure `values.yaml` has `SERVICE_MESH_TYPE: "Core"` (add at the end if
   missing).
2. If `values.schema.json` exists, ensure it has this exact property entry under
   `properties`, a root `"examples"` entry `{"SERVICE_MESH_TYPE": "Core"}`, and
   root `"additionalProperties": true`:

```json
    "SERVICE_MESH_TYPE": {
      "$id": "#/properties/SERVICE_MESH_TYPE",
      "type": "string",
      "title": "The SERVICE_MESH_TYPE schema",
      "description": "Service mesh type. Use `Core` for Cloud Core Mesh or `Istio` for Istio Ambient Mesh.",
      "enum": ["Istio", "Core"],
      "default": "Core",
      "internal": true
    }
```

### Step 8 — Preserve Helm templating

- Keep all `{{ .Values.X }}` expressions — never hardcode parameterized values
- An `indent N` inside a preserved expression is the exception to "verbatim": it encodes the
  depth of the block scalar it feeds, so recompute `N` for the target nesting and leave the
  rest of the expression untouched. A `TlsDef` PEM moving from `spec.tls.trustedCA` (depth 6)
  to a Secret's `stringData.ca.crt` (depth 4) becomes `| indent 4`; copying `indent 6` yields
  YAML that parses but leaves two stray spaces on every PEM line, and the certificate no
  longer loads
- Do not set `metadata.namespace` on generated resources — Helm installs them
  into the release namespace, and a source CR's namespace is not carried over
- Preserve `{{- if }}` conditionals, `{{- range }}` loops, `{{- include }}` calls
- If a named helper produces mesh-specific output, add `# ⚠ MANUAL REVIEW`
- Do not add comments to generated resources, with one exception: `# ⚠ MANUAL REVIEW`
  markers, which exist only as comments and are required wherever a trigger fires.
  The bar is on explanatory or decorative comments, not on review markers

### Step 9 — Validation checklist

After generating all files, verify:

- [ ] Every gateway name was either resolved from the chart or confirmed by the user before generating HTTPRoutes
- [ ] Every original file's CRs are wrapped in `Core` condition
- [ ] Every autogenerated file's resources are wrapped in `Istio` condition
- [ ] No `FacadeService` renders under Istio. The chart's own Service is named `{{ .Values.SERVICE_NAME }}` under Istio and `{{ .Values.DEPLOYMENT_RESOURCE_NAME }}` under Core, the Deployment name is unchanged, and no duplicate Service is generated. No `mesh` type Gateways — only their derived HTTPRoutes
- [ ] Every border route carries all three parents: `public-gateway`, `private-gateway` and `internal-gateway-service`
- [ ] backendRefs to the renamed Service use `{{ .Values.SERVICE_NAME }}`
- [ ] Every `ingress` / `egress` type Gateway **CR defined in this chart** produces an Istio
      Gateway. A chart that only routes to a platform gateway — `egress-gateway` and the other
      well-known names in [parent-refs-resolution.md](parent-refs-resolution.md) — defines no
      Gateway CR and must not invent one; it would collide with the platform-owned object
- [ ] `RouteConfiguration` → HTTPRoute parentRefs correctly use Gateway or Service kind
- [ ] Egress `https://` / `tlsConfigName` destinations → ServiceEntry + Hostname backendRef
      + TLS DestinationRule / Secret per [tls-def-mapping.md](tls-def-mapping.md)
- [ ] `TlsDef` wrapped in Core guard; `tls.enabled: false` / empty `tls` skip Istio TLS output
- [ ] Each HTTPRoute's `rules[]` are sorted by path specificity (most specific first) and contain at most 16 rules (split into `<name>-1`, `<name>-2`, … if >16)
- [ ] Rule-level `statefulSession` → DestinationRule added to the same output file
- [ ] `StatefulSession` with cookie → DestinationRule generated; delete/disabled requests skipped
- [ ] `StatefulSession` with `hostname`/`port` → DestinationRule generated per the endpoint-level targeting rules **and** `# ⚠ MANUAL REVIEW` comment added
- [ ] `LoadBalance` → DestinationRule from first policy; multi-policy cases get `# ⚠ MANUAL REVIEW` comment
- [ ] At most one DestinationRule per `spec.host` across all generated files; conflicts flagged
- [ ] `HttpFilters` + `RouteConfiguration` with `luaFilter` → `TrafficExtension` with `targetRefs`, `phase: STATS`, path guard in `inlineCode`
- [ ] Unresolved `luaFilter` names or gateway context → `# ⚠ MANUAL REVIEW` comment added
- [ ] `overridden: true` on any CR → `# ⚠ MANUAL REVIEW` comment added
- [ ] No hardcoded values where Helm expressions existed
- [ ] Only mesh-CR files were modified (plus `values.yaml` / `values.schema.json`, and the own-Service `metadata.name` when a FacadeService exists)
- [ ] YAML is valid (no unclosed blocks, correct indentation)

---

## Fields that MUST be flagged with `⚠ MANUAL REVIEW`

Each mapping file owns the triggers for the CR it converts, next to the rules they qualify, so a
trigger and its mapping cannot drift apart:

| CR | Triggers |
|---|---|
| `FacadeService` | [facade-service-mapping.md](facade-service-mapping.md) |
| `RouteConfiguration` | [route-configuration-mapping.md](route-configuration-mapping.md) |
| `TlsDef` and egress destinations | [tls-def-mapping.md](tls-def-mapping.md) |
| `StatefulSession` (standalone) | [stateful-session-mapping.md](stateful-session-mapping.md) |
| `StatefulSession` (rule-level) | [stateful-session-rule-mapping.md](stateful-session-rule-mapping.md) |
| `LoadBalance` | [load-balance-mapping.md](load-balance-mapping.md) |
| `HttpFilters` / Lua | [lua-filter-mapping.md](lua-filter-mapping.md) |

One trigger belongs to no single CR:

| Source | Trigger |
|---|---|
| Any template helper | `{{- include ... }}` renders mesh CRs — the helper is out of scope, so its output is unconverted |

## Output Summary (report after completion)

Write the contract report file first (see [Contract → Outputs](#outputs)), then
print this summary in chat:

```
Transformation complete.

Files modified:     <list> (Core condition wrapper added)
Files generated:    <list> (Istio resources)

Resources transformed:
  FacadeService             → Core only; own Service renamed to SERVICE_NAME under Istio (<N> instances)
  Gateway/ingress/egress    → Istio Gateway + HTTPRoute (<N> instances)
  Gateway/mesh              → omitted, east-west HTTPRoute only (<N> instances)
  RouteConfiguration        → HTTPRoute (<N> instances)
  StatefulSession           → DestinationRule (<N> instances)
  LoadBalance               → DestinationRule (<N> instances)
  Lua filters               → TrafficExtension (<N> instances)
  TlsDef                    → Secret + TLS DestinationRule (<N> instances)
  Egress external hosts     → ServiceEntry (<N> instances)
  Skipped (no cookie / disabled / no policies / no luaFilters / disabled TlsDef): <N>

Detected backend reference (for code-generated HTTPRoutes / Maven plugin):
  backendRefName: <name or "unresolved">
  backendRefPort: <port or "unresolved">
  # if unresolved, state why: no RouteConfiguration destinations found
  #                           | conflicting backends: <list of name:port>
  #                           | all destinations excluded (egress-external or
  #                             platform gateway) — nothing to detect, not a failure

Detected output labels (for Maven plugin / code-generated HTTPRoutes):
  labels: <k1=v1, k2=v2, ... or "unresolved">
  # if unresolved, state why: helper indirection not resolvable
  #                           | conflicting label definitions

Access control (always — collected: true, including an empty inventory):
  Legacy-public routes:
    - <from> (<CR name>, gateways: <list>)
  Forbidden rules omitted (not registered by the omitted rule):
    - <from> (<CR name>, gateways: <list>)
  Deny routes omitted, still tied to their source gateway:
    - <from> (<CR name>, gateways: <list>)
  Regex cuts (also copy these into the migration log; conflicts only when conflicts: true):
    - <sourceRule>: <original> → PathPrefix <replacement> (conflicts: <true|false>)
  No AuthorizationPolicy is generated by this skill — see public-gateway-authz-policy for the
  recommended manual-authoring workflow (generation only on explicit request).

Items needing manual review:
  <list every ⚠ MANUAL REVIEW hit — one line per hit>
```

---

## Reference Files

Read the mapping for a CR kind before transforming it — they contain schemas,
field-by-field rules, and full examples:

- [facade-service-mapping.md](facade-service-mapping.md) — FacadeService (Core only) and own-Service rename
- [gateway-mapping.md](gateway-mapping.md) — Gateway → Istio Gateway
- [route-configuration-mapping.md](route-configuration-mapping.md) — RouteConfiguration → HTTPRoute
- [parent-refs-resolution.md](parent-refs-resolution.md) — `spec.gateways` → `HTTPRoute.spec.parentRefs` priority procedure (border gateway widening, ingress/egress, mesh)
- [tls-def-mapping.md](tls-def-mapping.md) — egress TlsDef + https destinations → Secret, ServiceEntry, DestinationRule
- [stateful-session-rule-mapping.md](stateful-session-rule-mapping.md) — Rule-level StatefulSession → DestinationRule
- [stateful-session-mapping.md](stateful-session-mapping.md) — Standalone StatefulSession → DestinationRule
- [load-balance-mapping.md](load-balance-mapping.md) — LoadBalance → DestinationRule
- [lua-filter-mapping.md](lua-filter-mapping.md) — HttpFilters + RouteConfiguration → TrafficExtension
- [labels.md](labels.md) — Common label resolution
- [path-specificity-sorting](../path-specificity-sorting/SKILL.md) — Sort HTTPRoute `rules[]` by path specificity (shared with `httproute-from-code`)
- [public-gateway-authz-policy](../public-gateway-authz-policy/SKILL.md) — recommended manual authoring (and on-request draft generation) of the public-gateway `AuthorizationPolicy`, fed by this skill's `accessControl` report block
