## RouteConfiguration to HTTPRoute
Source:

    apiVersion: core.netcracker.com/v1
    kind: Mesh
    subKind: RouteConfiguration  ← must be present to identify as RouteConfiguration

Target:

    apiVersion: gateway.networking.k8s.io/v1
    kind: HTTPRoute

Input fields → Output fields:

    metadata:

        name: <n>       → used in HTTPRoute.metadata.name. Refer to `HTTPRoute name resolution`
        labels: { ... } → refer to common label resolution rules

    spec:

        namespace         string             OMIT
        gateways          []string           → spec.parentRefs          refer to parentRef resolution
        listenerPort      int                → spec.parentRef[].port   
        tlsSupported      bool               ignore
        virtualServices   []VirtualService   → one HTTPRoute per entry
        overridden        bool               OMIT ⚠ flag for MANUAL REVIEW if non-empty

### HTTPRoute name resolution

  Single virtualService in Mesh CR:
    
    HTTPRoute.metadata.name = Mesh CR metadata.name

  Multiple virtualServices in Mesh CR:
    
    HTTPRoute.metadata.name = Mesh CR metadata.name + "-" + virtualService.name

### RouteConfiguration.spec.gateways to HTTPRoute.spec.parentRefs

A priority-ordered procedure of its own — see
[parent-refs-resolution.md](parent-refs-resolution.md).

---

### VirtualService

  JSON key            Go type              Transformation
  ────────────────────────────────────────────────────────────────────────────────
  name                string               → HTTPRoute name suffix when multiple VSes exist
  hosts               []string             → parentRef Service names (mesh routes)
  rateLimit           string               OMIT  ⚠ flag for MANUAL REVIEW if non-empty
  addHeaders          []HeaderDefinition   → RequestHeaderModifier filter add[] (virtualService-level)
  removeHeaders       []string             → RequestHeaderModifier filter remove[] (virtualService-level)
  routeConfiguration  RouteConfig          → HTTPRoute rules[]
  overridden          bool                 OMIT  ⚠ flag for MANUAL REVIEW if non-empty

#### One virtualService name, several RouteConfigurations

Core Mesh keys a virtual host on `(gateway, virtualServices[].name)`, so every RouteConfiguration
that reuses a name on the same gateway contributes routes to one Envoy virtual host, and the
virtual-host-level `addHeaders` / `removeHeaders` of those CRs collapse into a single list —
one wins and the others are silently dropped. Charts hit this on `egress-gateway`, where several
RouteConfigurations conventionally use the same `egress-gw` virtual service.

Istio has no shared object: each RouteConfiguration becomes its own HTTPRoute and carries its own
copy of that CR's virtual-service-level headers, so after migration every CR's headers apply to its
own routes. A header the collapse used to discard starts being applied.

Scan the whole chart for the name before emitting virtual-service-level headers. A CR that declares
none — every header list rule-level — cannot collide and needs no scan. When the scan is not
possible, say so in the report rather than assuming either answer. When more than one
RouteConfiguration on the same gateway declares it with a different `addHeaders` / `removeHeaders`,
emit each HTTPRoute's own list and add `# ⚠ MANUAL REVIEW` recording that Core Mesh applied only one
of them. Rule-level headers are unaffected — they belong to a single route in both meshes.


### HTTPRoute.spec.hostnames resolution

Omit `hostnames` field in HTTPRoute.spec

#### Host normalization

  IF host = `*` - ignore it, do not propagate to spec.hostnames[]. If `*` occurs in east-west Route - MANUAL REVIEW required
  ELSE IF host contains ".":
    result = host.split(".")[0]
    e.g. "my-svc.namespace"    → "my-svc"
    e.g. "my-svc.ns:8080"     → "my-svc"
  ELSE:
    result = host unchanged
    e.g. "{{ .Values.SERVICE }}" → "{{ .Values.SERVICE }}"

---

### RouteConfig

  JSON key  Go type     Transformation
  ──────────────────────────────────────────────────
  version   string      OMIT
  routes    []RouteV3   → flatten all rules into HTTPRoute rules[]

After flattening, sort the resulting `rules[]` by path specificity using the
shared procedure in
[`path-specificity-sorting.md`](../path-specificity-sorting/SKILL.md)
— sort on each rule's match value after `regExp` root reduction (`match.prefix` / `match.path` /
the reduced `PathPrefix` value for a former `match.regExp`).

**16-rule limit (Gateway API `spec.rules` `maxItems: 16`):** an `HTTPRoute` CR must contain **at most 16 rules** (Kubernetes rejects more). If a sorted rule list has `> 16` entries, split it into consecutive chunks of up to 16 rules in the **same `-istio.yaml` file** (separated by `---`, inside the same Istio guard), repeating `parentRefs` and `metadata.labels`. Name the chunks `<base-name>-1`, `<base-name>-2`, … (no suffix when `≤ 16` rules).

---

### RouteV3

  JSON key     Go type           Transformation
  ──────────────────────────────────────────────────────────────────────────
  destination  RouteDestination  → backendRefs[] shared by all rules in this RouteV3
  rules        []Rule            → one HTTPRoute.Rule Rule entry

---

### RouteDestination

  JSON key       Go type         Transformation
  ──────────────────────────────────────────────────────────────────────────────────
  endpoint       string          → parse host + port for HTTPRoute.spec.rules[].backendRefs[].name and .port
  cluster        string          ignore for in-cluster backends; egress external
                                 destinations use it as ServiceEntry metadata.name
                                 (see [tls-def-mapping.md](tls-def-mapping.md))
  tlsSupported   bool            ignore
  tlsEndpoint    string          egress external destination: parse host and port from it
                                 instead of `endpoint` when non-empty, and ⚠ MANUAL REVIEW.
                                 In-cluster destination: ignore, no flag.
                                 See "tlsEndpoint on an egress destination" in
                                 [tls-def-mapping.md](tls-def-mapping.md)
  httpVersion    *int32          OMIT ⚠ flag for MANUAL REVIEW if non-empty
  tlsConfigName  string          ignore for in-cluster backends; on an egress
                                 gateway this selects a cluster-level TlsDef
                                 (see [tls-def-mapping.md](tls-def-mapping.md))
  circuitBreaker CircuitBreaker  OMIT ⚠ flag for MANUAL REVIEW if non-empty
  tcpKeepalive   *TcpKeepalive   OMIT ⚠ flag for MANUAL REVIEW if non-empty

When this RouteConfiguration attaches to a resolved **egress** gateway, resolve each
destination with [tls-def-mapping.md](tls-def-mapping.md) **before** the in-cluster
parser below. That mapping emits ServiceEntry, Secret, DestinationRule, Hostname
`backendRef`, and Host rewrite for `https://` / `tlsConfigName` / FQDN endpoints.

#### Endpoint to backendRef resolution

On an egress external destination, resolve the address from `tlsEndpoint` first when it is set —
see [tls-def-mapping.md](tls-def-mapping.md), "tlsEndpoint on an egress destination". The parser
below is otherwise unchanged.


Endpoint parsing — pattern: http://<name>:<port>
    
    name: everything between "http://" and last ":"
          preserve Helm expressions exactly
          e.g. http://{{ .Values.DEPLOYMENT_RESOURCE_NAME }}:8080
               → name: "{{ .Values.DEPLOYMENT_RESOURCE_NAME }}"
          e.g. http://public-gateway-service:8080
               → name: "public-gateway-service"
    port: number after last ":"
          e.g. :8080 → 8080

Service rename (see [facade-service-mapping.md](facade-service-mapping.md)): under Istio the
service's own Service is named `{{ .Values.SERVICE_NAME }}`, and it is named
`{{ .Values.DEPLOYMENT_RESOURCE_NAME }}` only under Core. When the parsed `name` is
`{{ .Values.DEPLOYMENT_RESOURCE_NAME }}`, or is the name of the chart's Service that gets
renamed, emit backendRef `name: "{{ .Values.SERVICE_NAME }}"`. The port is unchanged. Every
other name is kept verbatim.

Examples:

    "http://{{ .Values.DEPLOYMENT_RESOURCE_NAME }}:8080" → host="{{ .Values.DEPLOYMENT_RESOURCE_NAME }}", port=8080
                                                            → backendRef name "{{ .Values.SERVICE_NAME }}" (Service rename)
    "http://public-gateway-service:8080"                 → host="public-gateway-service",                 port=8080
    "my-service:9090"                                    → prepend http:// → host="my-service",            port=9090

Always set `weight: 1` for every backendRef

Output:

```yaml
  backendRefs:
  - group: ''
    kind: Service
    name: <hostname from destination.endpoint>
    port: <port from destination.endpoint>
    weight: 1
```

---

### Rule

  JSON key        Go type            Transformation
  ────────────────────────────────────────────────────────────────────────────────────────
  match           RouteMatch         → matches[] (see RouteMatch below)
  prefixRewrite   string             → URLRewrite filter path.ReplacePrefixMatch (when non-empty)
  hostRewrite     string             → URLRewrite filter hostname (when non-empty).
                                       Egress external destinations always set hostname
                                       to the endpoint host even if this field is empty
                                       — see [tls-def-mapping.md](tls-def-mapping.md)
  addHeaders      []HeaderDefinition → RequestHeaderModifier add[] (rule-level, merged with VS-level)
                  (filters[] order: RequestHeaderModifier first, then URLRewrite. Gateway API does
                   not order these two, so this is for diffability against a regenerated file)
  removeHeaders   []string           → RequestHeaderModifier remove[] (rule-level, merged with VS-level)
  timeout         *int64             → timeouts.request: "<value>ms"  (value is milliseconds)
  allowed         *bool              → when false then refer to `Forbidden rule processing (allowed: false)`
  idleTimeout     *int64             OMIT  ⚠ flag for MANUAL REVIEW if non-nil
  statefulSession *StatefulSession   → DestinationRule (see [stateful-session-rule-mapping.md](stateful-session-rule-mapping.md))
  rateLimit       string             OMIT  ⚠ flag for MANUAL REVIEW if non-empty
  deny            *bool              → when non-nil (true) refer to `Deny rule processing (deny: true)`
  luaFilter       string             OMIT from HTTPRoute → TrafficExtension in the same pass, see [lua-filter-mapping.md](lua-filter-mapping.md)

---

### Forbidden rule processing (`allowed: false`)

Per [docs/istio/allowed-and-forbidden-routes.md](https://github.com/Netcracker/qubership-core-control-plane/blob/main/docs/istio/allowed-and-forbidden-routes.md),
Istio's Gateway API has no "allowed but return 404" rule. Do not emit a `backendRefs`-less rule
or a direct-response filter. Restrictions from `allowed: false` apply on the public gateway. Do
not forbid the route on the private gateway.

Record every such rule in the skill's report under `accessControl.forbidden[]`:

- `from`: a **plain path** — the `prefix`/`path` value, or for a `regExp` its reduced `PathPrefix`
  root (see `regExp reduction`; a too-general root is not added to `legacyPublic`, `forbidden`, or
  `deny`, and is still recorded under `regexReductions` with `conflicts: true`).
  Never put a regex string here: `AuthorizationPolicy` does not understand regex.
- `matchType`: `prefix` or `reduced-regexp`. A `path` value is recorded as `prefix` too: the old
  mesh has no exact-match case to special-case. A non-conflicting `reduced-regexp` does not get
  `needsReview`; a conflicting one does (see `regExp reduction`).
- `cr`: the source `RouteConfiguration`/`Mesh` CR name.
- `gateways`: the source `spec.gateways` list, unchanged.
- `methods`: include **only** when the rule's `match.headers[]` contains a matcher on the
  pseudo-header `:method` (i.e. a legacy method restriction); omit the field otherwise.

Record `gateways` as the CR's `spec.gateways` list. What you emit depends on that list:

- Source gateways include `public-gateway-service`: omit the HTTPRoute rule. Add one
  `# ⚠ MANUAL REVIEW` line and a `needsReview:` entry: "Forbidden rule `<from>` was omitted.
  Check whether a remaining rule and the public-gateway AuthorizationPolicy cover this path."
  This is the only `allowed: false` case that gets that review. Decide this case from the source
  `spec.gateways` only. Every border route gets the `public-gateway` parent, so that parent is
  never the trigger.
- Source is `private-gateway-service` or `internal-gateway-service` only: emit the rule with the
  same three border parents as every other border route (see
  [parent-refs-resolution.md](parent-refs-resolution.md) PRIORITY 0). Everything is allowed on
  private and internal. Public-gateway denies by default, and the path is not in
  `legacyPublic[]`, so it never gets an ALLOW. Record `forbidden[]` with those source gateways.
  Do not say the path was omitted from every gateway, and do not add a private deny.
- Non-border source (egress, mesh): omit the rule. Record `forbidden[]` with the source gateway.
  Do not describe the path as public, and do not move it onto `public-gateway`. Do not add the
  public-gateway review line above.

**Nothing left to emit:** if every rule of a `RouteConfiguration` is omitted (a public or
non-border forbidden rule, a deny, or a too-general `regExp`), emit no `HTTPRoute` for it
(never `rules: []`). A private or internal `allowed: false` rule is emitted, so it keeps the
HTTPRoute. If no Istio resource remains for the whole file, do not create its `-istio.yaml`;
still wrap the original in the Core guard and add a `needsReview:` entry "`<CR>` produced no
Istio resources: all rules were omitted."

### Deny rule processing (`deny: true`)

Legacy `deny: true` let a route override an already-allowed route (e.g. one an OOB configuration
allowed) with a forced 404 — see [docs/istio/allowed-and-forbidden-routes.md](https://github.com/Netcracker/qubership-core-control-plane/blob/main/docs/istio/allowed-and-forbidden-routes.md).
Gateway API has no per-gateway deny rule. **Omit the rule.** Always add `# ⚠ MANUAL REVIEW`
(this is a narrower, more surprising case than a plain forbidden route, because it overrides
something already allowed elsewhere).

Record it in the report under `accessControl.deny[]`, using the same fields as `forbidden[]`
(`from`, `matchType`, `cr`, `gateways`, optional `methods`). `gateways` is the CR's
`spec.gateways` list — keep the source gateway, including `egress-gateway` or a custom gateway.
A `needsReview:` entry names that gateway: "Deny route `<from>` applies to `<gateways>`. Draft a
public-gateway DENY only when the source includes `public-gateway-service`." Do not move an egress
or custom-gateway deny onto the public gateway in this report.

### RouteMatch

  JSON key  Go type          Transformation
  ───────────────────────────────────────────────────────────────────────────────────────
  prefix    string           → path.type: PathPrefix,        value: <prefix>, matchType prefix
  path      string           → path.type: PathPrefix,        value: <path>,   matchType prefix
  regExp    string           → reduce to a PathPrefix root, see `regExp reduction` below
  headers   []HeaderMatcher  → matches[].headers[]

  Path match type — mutually exclusive, apply first non-empty in this priority:
    1. prefix  → PathPrefix, matchType prefix
    2. path    → PathPrefix, matchType prefix
    3. regExp  → PathPrefix root (never RegularExpression — see below)

#### regExp reduction

Gateway API `RegularExpression` path matches are no longer emitted for `RouteMatch.regExp` (header
matcher `safeRegexMatch` etc. are unaffected — see HeaderMatcher below). Reduce the regex to a
`PathPrefix` root instead, mirroring the root reduction `httproutes-generator-maven-plugin` /
`httproutes-generator-spring-maven-plugin` apply to annotation routes:

1. Strip a leading `^` anchor if present.
2. Cut the pattern at the first regex metacharacter (`(`, `[`, `.`, `*`, `+`, `?`, `{`, `|`, `\`,
   `$`) or templated segment. Everything before the cut, up to the last complete `/`-separated
   segment, becomes the `PathPrefix` value.
3. Apply `prefixRewrite` (if set) as usual — it is independent of this reduction.
4. **Too-general root — conflict, do not emit:** if the reduced prefix is exactly `/`, `/api`,
   `/vN`, `/api/vN`, or `/vN/api` (N = one or more digits; case-insensitive; trailing slash
   ignored), it names no API resource or service. A broad prefix can match additional requests as
   a fallback when no higher-precedence rule applies. Do not emit the rule. Add
   `# ⚠ MANUAL REVIEW` quoting the original `regExp` value, and a `needsReview:` entry worded
   "regExp `<value>` reduces to the too-general prefix `<prefix>` — express it as a PathPrefix
   match by hand." This is **not** a forbidden route: do not add it to `legacyPublic` /
   `forbidden` / `deny`. Still record it under `regexReductions` with `conflicts: true`.
5. **Specific root.** Any other reduced prefix is emitted as a normal `PathPrefix` rule. Do not
   add `# ⚠ MANUAL REVIEW` for the cut itself. Record every conversion, conflict or not, under
   `accessControl.regexReductions`:
   `cr`, `sourceRule` (virtualService name and rule index), `original` (the `regExp` text),
   `replacement` (`PathPrefix` value). Set `conflicts: false` unless item 4 or item 7 applies.
   The orchestrator copies this list into the migration log. A non-conflicting cut is not a
   manual-review item.
6. **Equivalent rules:** drop a rule only when the normalized match and the behavior are the same.
   Normalized match = path type + value, header matches, and query matches. Behavior = filters
   (header modifiers, URLRewrite, and any other filter), `timeouts`, rewrite, and `backendRefs`.
   Drop that duplicate silently. Different headers or query matches are distinct matches: keep
   both, with no flag.
7. **Same normalized match, different behavior:** keep both rules. Add `# ⚠ MANUAL REVIEW` and a
   `needsReview:` entry naming the path and the fields that differ (filters, timeouts, rewrite,
   or backend). Dropping either rule would change which requests are routed or which filters run.
   When a `regExp` reduction produced the shared match, set that `regexReductions` entry's
   `conflicts: true`. This is the conflict the cut must highlight.

---

### HeaderMatcher

  JSON key        Go type    Transformation
  ────────────────────────────────────────────────────────────────────────────────
  name            string     → matches[].headers[].name
  exactMatch      string     → matches[].headers[].value; omit `type`, since Exact is the
                               Gateway API default and every example here omits it
  value           string     → same as exactMatch (legacy alias)
  safeRegexMatch  string     → type: RegularExpression, value verbatim
  prefixMatch     string     → type: RegularExpression, value `<escaped>.*`
  suffixMatch     string     → type: RegularExpression, value `.*<escaped>`
  presentMatch    bool       true  → type: RegularExpression, value `.*`
                              false → OMIT ⚠ flag (means "header absent", see Inversion)
  rangeMatch      RangeMatch OMIT ⚠ flag for MANUAL REVIEW if start or end is set
  invertMatch     bool       not a matcher — see Inversion below

Source YAML may use `match.headerMatchers` (docs) or `match.headers` (API json tag).
Treat both as this list.

#### Which specifier wins

Core Mesh sets exactly one specifier, in this order, and ignores the rest:

```text
suffixMatch → safeRegexMatch → rangeMatch → presentMatch → prefixMatch → exactMatch
```

Follow the same order when a CR sets more than one, so the converted route matches what the
original did rather than what the YAML appears to say.

#### Regular expressions are full matches

Core Mesh emits Envoy `safe_regex`, which evaluates as an RE2 **full** match, and Istio compiles
Gateway API `RegularExpression` to the same. Two consequences:

- `safeRegexMatch` carries over verbatim — the semantics are identical, no anchoring needed.
- A synthesized prefix must be `<value>.*` and a suffix `.*<value>`. A bare `^<value>` matches
  nothing under full-match semantics, and the route would silently stop matching.

Escape RE2 metacharacters in the literal before synthesizing: `prefixMatch: v1.2` becomes
`v1\.2.*`, not `v1.2.*`, which would also match `v1x2`.

#### Inversion

`invertMatch` is a modifier on whichever specifier is set, not a specifier of its own — Core Mesh
builds the matcher and then negates it. Gateway API has no negated header match: `HTTPHeaderMatch`
offers only `Exact` and `RegularExpression`, with no inversion field. Istio's own `VirtualService`
has `withoutHeaders`, but that is not Gateway API and not what this mapping emits.

So `invertMatch: true` makes the whole matcher unconvertible whatever else it sets: OMIT the header
match and `# ⚠ MANUAL REVIEW`. The same applies to `presentMatch: false`, which is inversion by
another name.

Dropping an inverted matcher **widens** the route — it will match requests the original excluded —
so the flag has to be acted on rather than noted.

---

### HeaderDefinition  (used in VirtualService.addHeaders and Rule.addHeaders)

  JSON key  Go type  Transformation
  ──────────────────────────────────────────────────────────────────────
  name      string   → RequestHeaderModifier.add[].name
  value     string   → RequestHeaderModifier.add[].value

---

### StatefulSession  (rule-level — generates DestinationRule)

  version, namespace, cluster, hostname, gateways, port,
  enabled, cookie, route, overridden

  → See [stateful-session-rule-mapping.md](stateful-session-rule-mapping.md).
  → A DestinationRule is generated for the route's destination host.
  → The DestinationRule is written after the HTTPRoute in the same output file (`---` separator).

---

### Fields that MUST be flagged with `# ⚠ MANUAL REVIEW`

| Source | Field | Trigger |
|---|---|---|
| `RouteConfiguration.spec` | `overridden` | non-empty |
| `VirtualService` | `rateLimit` / `overridden` | non-empty |
| `VirtualService.hosts[]` | `*` host | appears on an east-west (mesh) route |
| `RouteDestination` | `cluster` / `httpVersion` / `circuitBreaker` / `tcpKeepalive` | non-empty; `cluster` is **not** flagged on egress external destinations (used as ServiceEntry name) |
| `VirtualService.name` | reused on the same gateway **and this CR emits virtual-service-level headers** | the reused names carry different `addHeaders` / `removeHeaders`; Core Mesh keeps one list, Istio gives each HTTPRoute its own. A CR whose headers are all rule-level does not fire this |
| `RouteV3.Rule` | `idleTimeout` / `rateLimit` | non-empty / non-nil |
| `RouteV3.Rule` | `deny: true` | always flagged — rule omitted, see `Deny rule processing (deny: true)` |
| `RouteV3.Rule` | `allowed: false` | source `spec.gateways` includes `public-gateway-service`: omit the rule and check whether a remaining rule and the public-gateway AuthorizationPolicy cover the path. Do not use this flag for a private, internal, or non-border source |
| `RouteMatch` | same normalized match, different filters, timeouts, rewrite, or backend | see `regExp reduction` item 7 — both kept |
| `RouteMatch` | `regExp` reducing to a too-general `PathPrefix` root (`/`, `/api`, `/vN`, `/api/vN`, `/vN/api`) | see `regExp reduction` — rule omitted |
| `HeaderMatcher` | `invertMatch: true` or `presentMatch: false` | Gateway API has no negated header match; dropping it widens the route |
| `HeaderMatcher` | `rangeMatch` | numeric range has no Gateway API equivalent |
