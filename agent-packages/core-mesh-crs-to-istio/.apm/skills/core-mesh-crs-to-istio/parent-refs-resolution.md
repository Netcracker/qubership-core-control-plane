## RouteConfiguration.spec.gateways to HTTPRoute.spec.parentRefs

Resolving which Gateway or Service an HTTPRoute attaches to, in priority order. Split out of
[route-configuration-mapping.md](route-configuration-mapping.md), which walks the CR's fields; this
is a decision procedure rather than a field mapping, and is also consulted on its own.

Source field: 
    
    RouteConfiguration.spec.gateways

Target field: 

    HTTProute.spec.parentRefs

Mapping:

  PRIORITY 0 — Border gateway group:

    parentRef type: Gateway + Gateway + Service
    mapping: one-to-many
    condition: `spec.gateways` contains ANY of `public-gateway-service`,
        `private-gateway-service`, `internal-gateway-service`
    reason: per https://github.com/Netcracker/qubership-core-control-plane/blob/main/docs/istio/allowed-and-forbidden-routes.md,
        legacy per-gateway visibility is not copied as 404 routes. In Istio every border route
        is registered on the public, private and internal gateways as the **same set of
        routes**. Everything is allowed on the private and internal gateways. The public gateway
        is forbidden by default: Cloud-Core's deny-unless-permit policy blocks every path there
        until the service's own public-gateway AuthorizationPolicy ALLOWs it. No
        project-level policy outside the service chart ever ALLOWs a migrated service's routes,
        so attaching a formerly private route to `public-gateway` does not expose it.

    Emit all three parents below for every RouteConfiguration/virtualService whose
    `spec.gateways` lists any border name. It makes no difference whether that is
    `public-gateway-service`, `private-gateway-service`, `internal-gateway-service`, or any
    combination of them. There is no public-attachment gate, no `publicGatewayAccess` input and
    no withheld list. Never emit a private-gateway forbid. Which paths are actually reachable
    from outside is decided only by the public-gateway AuthorizationPolicy (see
    `public-gateway-authz-policy`), which allows only the formerly public paths
    (`accessControl.legacyPublic[]`).

    parentRefs emitted for every border route (exactly these three):

```yaml
spec:
    parentRefs:
    - group: gateway.networking.k8s.io
      kind: Gateway
      name: public-gateway
    - group: gateway.networking.k8s.io
      kind: Gateway
      name: private-gateway
    - group: ''
      kind: Service
      name: internal-gateway-service
```

    `internal-gateway-service` never carries a `port` and never uses `virtualService.hosts[]` for
    naming — it is always the fixed Service name above.

    This priority takes effect for the **whole** RouteConfiguration/virtualService once any one
    border name appears in `spec.gateways`; it is not narrowed per-rule. A CR that lists only
    `private-gateway-service`, one that lists `public-gateway-service`, and one that lists all
    three produce the same three parents.

    If `spec.gateways` **also** lists non-border gateways (egress, ingress, mesh), keep them: emit
    the three border parents **plus** the parentRefs those names resolve to under PRIORITY 1-3,
    without duplicate entries.

    Legacy charts often carry one RouteConfiguration per border gateway with the same paths. After
    they share parents they can produce identical rules. Within one output file, keep such a rule
    once only when parents, normalized match (path, headers, query), filters, timeouts, and
    backend are the same. Across files, leave them — the validation skill reports them as
    duplicates for a human to resolve.

  PRIORITY 1 — Platform gateway table (non-border):

    parentRef type: Gateway
    mapping: one-to-one 
    condition: gateway is in list of platform Gateways, and is NOT one of the three border names
        handled by PRIORITY 0
    parentRef name resolution:
        source name              parentRef name
        egress-gateway          → egress-gateway

        kind: Gateway
        group: gateway.networking.k8s.io

Example:
```yaml
spec: 
    parentRefs:
    - group: gateway.networking.k8s.io
      kind: Gateway
      name: egress-gateway
```

  PRIORITY 2 — ingress/egress gateway:

    parentRef type: Gateway
    mapping: one-to-one 
    condition: gateway is in list of discovered ingress/egress Gateways
    parentRef name resolution:
        name = ingress/egress Gateway name

        kind: Gateway
        group: gateway.networking.k8s.io
        name: <gateway metadata.name value>

Example:
```yaml
spec: 
    parentRefs:
    - group: gateway.networking.k8s.io
      kind: Gateway    
      name: <ingress/egress Gateway name>
```

  PRIORITY 3 — Mesh Gateway (discovered, not a border name):

    parentRef type: Service
    mapping: one-to-many (one parentRef per host entry)
    condition: gateway is in list of discovered mesh Gateways and is NOT `internal-gateway-service`
        (that name is always handled by PRIORITY 0, never reaches this priority)
    parentRef name resolution:
        normalized host from virtualService.hosts[]
    port: never set.

Example:
```yaml
spec:
    parentRefs:
    - kind: Service
      group: ''
      name: <normalized host from virtualService.hosts[0]>
    - kind: Service
      group: ''
      name: <normalized host from virtualService.hosts[1]>
    ...        
```
