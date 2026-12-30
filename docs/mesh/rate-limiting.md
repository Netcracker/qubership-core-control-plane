# Rate Limiting in Gateways

This article covers rate limiting in Service Mesh gateways. 


[[_TOC_]]

## Global limits across gateway replicas

Control Plane can configure the public and private gateways to call Qubership Rate Limiter over the Envoy v3
rate limit service (RLS) protocol. The operator and service own the policies and shared counters.
A gateway can use either local or global limits. Control Plane rejects a change that would enable both on the
same gateway. Remove local `rateLimit` references before enabling `GlobalRateLimit`, or apply `exists: false`
to the global resource before enabling local limits. Other gateways can use a different mode.
A local definition without a matching route or virtual service does not enable limiting. If a reference arrives
before its definition, Control Plane checks for a conflict when the definition arrives.

Install the Rate Limiter service chart with `SERVICE_MESH_TYPE: Core`. Both gateways are enabled by default.
The following example makes the private gateway reject requests when the rate limit service is unavailable.

```yaml
SERVICE_MESH_TYPE: Core
gateways:
  public:
    enabled: true
    domain: gateway.public
  private:
    enabled: true
    domain: gateway.private
    failClosed: true
```

The chart renders a [Mesh CR with subKind GlobalRateLimit](../../control-plane/envoy/cache/testdata/global-rate-limit.yaml)
for each configured gateway. Core Operator forwards it as `nc.core.mesh/v3` kind `GlobalRateLimit` to
`/api/v3/apply-config`. Control Plane stores the configuration on the gateway and updates Envoy through xDS.

- `spec.gateways` selects one of `public-gateway-service` and `private-gateway-service`. Use one CR per gateway.
- `spec.typed_config` contains the HTTP filter settings from the Istio EnvoyFilter, including the domain,
  timeout, failure behavior, response codes, headers, statistics, runtime percentages and gRPC service.
- `spec.rate_limits` contains the virtual host descriptor actions. Control Plane attaches them to the global
  filter for all routes on the selected gateway.
- Set `spec.exists: false` and wait for reconciliation before deleting the CR. This removes the filter and its
  cluster. Set `gateways.<role>.enabled: false` in the Rate Limiter chart to generate the removal request.
  Disable both gateways and wait for reconciliation before uninstalling the chart or switching to Istio.

Create a `RateLimitPolicy` for each domain in the Rate Limiter namespace. The policy name and `spec.domain` must
match the gateway's domain. Unknown domains allow requests. Use distinct domains to keep the counters separate.

The chart sends one descriptor with the path, method and, when present, the authorization header as `token` and
the request ID as `request_id`. Control Plane resolves the Service from the Envoy gRPC authority
`rate-limiter.<namespace>.svc.cluster.local` and uses plaintext HTTP/2 on port 9000. Restrict who can apply
these resources, protect the connection and verify tokens before relying on identity-based limits.

The chart defaults to HTTP 429 for over-limit requests and allows traffic if RLS fails or exceeds 50 ms.
Set `gateways.private.failClosed: true` to return 503 on a private gateway check failure.

## Local limits per gateway replica

You can configure rate limit by setting amount of allowed requests per second for any route, or for the entire virtualService (in terms of control-plane v3 API). All the requests above the allowed limit will be rejected by gateway with HTTP status code 429. 

Please note, that per-virtualService rate limit configuration is forbidden for public, private and internal gateways:  these 3 gateways only support per-route rate limiting. 

## How to set up rate limit
To set up rate limit you need to register two configurations in control-plane (order does not matter): 

1. RateLimit configuration with the unique RateLimit config name;
2. RouteConfiguration with virtualService or route that refers to the RateLimit configuration by its name. 

There are several ways to register both RateLimit and RouteConfiguration: 

1. [Control-Plane REST API](../api/control-plane-api.md)
2. [Declarative API](./development-guide.md#routes-registration-using-configuration-files)

Below are some examples of declarative rate limit configuration.  

## Example

Here is an example of `routes-configuration.yaml` with explanation:

```yaml
---
apiVersion: nc.core.mesh/v3
kind: RateLimit
spec:
  name: ${ENV_SERVICE_NAME}-default-rate-limit
  priority: PROJECT
  limitRequestPerSecond: 100
---
apiVersion: nc.core.mesh/v3
kind: RateLimit
spec:
  name: ${ENV_SERVICE_NAME}-catalog-rate-limit
  priority: PROJECT
  limitRequestPerSecond: 50
---
apiVersion: nc.core.mesh/v3
kind: RateLimit
spec:
  name: ${ENV_SERVICE_NAME}-orders-post-put-rate-limit
  priority: PROJECT
  limitRequestPerSecond: 4
---
apiVersion: nc.core.mesh/v3
kind: RateLimit
spec:
  name: ${ENV_SERVICE_NAME}-orders-get-rate-limit
  priority: PROJECT
  limitRequestPerSecond: 10
---
apiVersion: nc.core.mesh/v3
kind: RouteConfiguration
metadata:
  name: ${ENV_SERVICE_NAME}-routes
  namespace: "${ENV_NAMESPACE}"
spec:
  gateways: ["tbapi-gateway"]
  virtualServices:
  - name: "${ENV_SERVICE_NAME}"
    hosts: ["${ENV_SERVICE_NAME}"]
    rateLimit: "${ENV_SERVICE_NAME}-default-rate-limit"
    routeConfiguration:
      version: "${ENV_DEPLOYMENT_VERSION}"
      routes:
      - destination:
          cluster: "${ENV_SERVICE_NAME}"
          endpoint: http://${DEPLOYMENT_RESOURCE_NAME}:8080
        rules:
        - match:
            prefix: /api/{version}/tbapi/catalogManagement
          prefixRewrite: /api/{version}/catalogManagement
          rateLimit: "${ENV_SERVICE_NAME}-catalog-rate-limit"
        - match:
            prefix: /api/{version}/tbapi/catalogExport
          prefixRewrite: /api/{version}/catalogExport
          rateLimit: "${ENV_SERVICE_NAME}-catalog-rate-limit"
        - match:
            prefix: /api/{version}/tbapi/orderManagement
            headerMatchers:
            - name: ":method"
              safeRegexMatch: "^(POST|Post|post|PUT|Put|put)$"
          prefixRewrite: /api/{version}/orderManagement
          rateLimit: "${ENV_SERVICE_NAME}-orders-post-put-rate-limit"
        - match:
            prefix: /api/{version}/tbapi/orderManagement
            headerMatchers:
            - name: ":method"
              exactMatch: "GET"
          prefixRewrite: /api/{version}/orderManagement
          rateLimit: "${ENV_SERVICE_NAME}-orders-get-rate-limit"
        - match:
            prefix: /tbapi/swagger-ui/
        - match:
            prefix: /tbapi/v3/api-docs
```

In this example several different rate limits configured for different routes:
* Routes `/api/{version}/tbapi/catalogManagement` and `/api/{version}/tbapi/catalogExport` share limit of `50` requests per second, which means that overall number of requests to these two routes each second will be not greater than `50`. 
* Route `/api/{version}/orderManagement` with `PUT` and `POST` method matcher has rate limit of `4` requests per second, which means that overall number of `PUT` and `POST` requests to this endpoint each second will be not greater than `4`. 
* All the other requests to route `/api/{version}/orderManagement` (methods `GET`, `DELETE`, etc.) will be limited by `10` requests per second overall. 
* Requests to `/tbapi/swagger-ui/` and `/tbapi/v3/api-docs` do not have per-route RateLimit configuration, so they will be limited by the RateLimit config on virtualService level, and overall number of requests to these two routes  each second will be not greater than `100`. 
