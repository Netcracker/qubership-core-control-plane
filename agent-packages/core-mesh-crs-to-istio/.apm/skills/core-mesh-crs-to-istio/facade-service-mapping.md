## § FacadeService

### Fixed rule: FacadeService is not rendered under Istio, and the Service is renamed

Always apply this rule. It is fixed, not a question for the user:

| Object | Core (`SERVICE_MESH_TYPE=Core`) | Istio (`SERVICE_MESH_TYPE=Istio`) |
|---|---|---|
| `FacadeService` | rendered unchanged, inside the Core guard | **not rendered**. Generate no Istio sibling and no Service from it |
| The chart's own `Service` (the one that selects the service's pods) | name `{{ .Values.DEPLOYMENT_RESOURCE_NAME }}`, unchanged | name `{{ .Values.SERVICE_NAME }}` |
| `Deployment` | name `{{ .Values.DEPLOYMENT_RESOURCE_NAME }}` | name `{{ .Values.DEPLOYMENT_RESOURCE_NAME }}`, **never changed** |

Why: under Core the FacadeService named `{{ .Values.SERVICE_NAME }}` is the mesh entry point in
front of the pods. Under Istio the waypoint takes that role, so the plain Service itself must
carry the name `{{ .Values.SERVICE_NAME }}`, which is the address clients and east-west
HTTPRoute parents use. A second Service generated from the FacadeService would duplicate it.
Both names usually default to the same value.

### Steps

1. Wrap every FacadeService document in the Core guard (SKILL.md Step 3). Never emit a
   `-istio` document for it.
2. Find the chart's own Service: a `kind: Service` template whose `metadata.name` is
   `{{ .Values.DEPLOYMENT_RESOURCE_NAME }}`, or whose selector matches the Deployment's pod
   labels (usually `name: '{{ .Values.DEPLOYMENT_RESOURCE_NAME }}'`).
3. Rewrite **only** that Service's `metadata.name` value, keeping the original quoting style:

   ```yaml
   metadata:
     name: '{{ if eq .Values.SERVICE_MESH_TYPE "Istio" }}{{ .Values.SERVICE_NAME }}{{ else }}{{ .Values.DEPLOYMENT_RESOURCE_NAME }}{{ end }}'
   ```

   Leave `labels`, `selector`, `ports` and every other field unchanged. The Core render must be
   byte-identical to the original. Do not touch the Deployment, the ServiceMonitor, or any
   label/selector that uses `DEPLOYMENT_RESOURCE_NAME`, because those select by label, not by
   Service name.
4. **Idempotency:** if `metadata.name` already contains the conditional above, or already
   resolves to `{{ .Values.SERVICE_NAME }}` in both modes, leave it.
5. **No own Service in the chart:** generate one in the FacadeService's `-istio` sibling, inside
   the Istio guard, named `{{ .Values.SERVICE_NAME }}`, with ports from the FacadeService per
   *Port mapping* below and selector `name: '{{ .Values.DEPLOYMENT_RESOURCE_NAME }}'`. This
   is the only case where a FacadeService produces Istio output.
6. **Several candidate Services** (more than one matches step 2): do not guess. Add
   `unresolved:` id `service-rename`, listing the candidates as options.
7. The backendRef of every generated HTTPRoute that pointed at the renamed Service becomes
   `{{ .Values.SERVICE_NAME }}` (see route-configuration-mapping.md, *Endpoint to backendRef
   resolution*). The report's `backendRef.name` is `{{ .Values.SERVICE_NAME }}`.
8. Record the Service file under `filesModified`. Add one `needsReview` line only when
   `SERVICE_NAME` and `DEPLOYMENT_RESOURCE_NAME` have different defaults in `values.yaml`:
   clients that call the `DEPLOYMENT_RESOURCE_NAME` host break under Istio.

### Port mapping (only for step 5, no own Service)

  IF spec.gatewayPorts[] is non-empty:
    generate one port entry per GatewayPorts item:
      name:       GatewayPorts.name  (use "web" if name is empty)
      port:       GatewayPorts.port
      targetPort: GatewayPorts.port
      protocol:   GatewayPorts.protocol in UPPER CASE (omit field if empty)
  ELSE IF spec.port > 0:
    generate single port entry:
      name: web
      port: spec.port
      targetPort: spec.port
  ELSE:
    generate no ports + add: # ⚠ MANUAL REVIEW: no port defined

  metadata.labels / metadata.annotations → copy ALL from the FacadeService (omit block if empty)
  spec.env, spec.gateway, spec.gatewayType, spec.allowVirtualHosts, spec.replicas,
  spec.masterConfiguration, spec.hpa, spec.ingresses → OMIT

Output template (step 5 only):
  {{- if eq .Values.SERVICE_MESH_TYPE "Istio" }}
  kind: Service
  apiVersion: v1
  metadata:
    name: '{{ .Values.SERVICE_NAME }}'
    labels:                         <- omit block if source has no labels
      <copy all verbatim>
    annotations:                    <- omit block if source has no annotations
      <copy all verbatim>
  spec:
    ports:
    - name: web
      port: <spec.port>
      targetPort: <spec.port>
    selector:
      name: '{{ .Values.DEPLOYMENT_RESOURCE_NAME }}'
  {{- end }}

### Detect mesh Gateway name
IF FacadeService contains `spec.gateway` field
  memorize `spec.gateway` value as corresponding mesh Gateway name
ELSE 
  memorize `metadata.name` + "-gateway" as corresponding mesh Gateway name

The composite/mesh gateway (`spec.gateway`, `spec.replicas`, `spec.masterConfiguration`,
`spec.hpa`) has no Istio equivalent, because the waypoint replaces it. That is expected and
needs no review line.

---

### Fields that MUST be flagged with `# ⚠ MANUAL REVIEW`

| Source | Field | Trigger |
|---|---|---|
| `FacadeService` | neither `spec.port` nor `spec.gatewayPorts` | only when step 5 generates a Service |
