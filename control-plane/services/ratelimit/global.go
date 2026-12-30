package ratelimit

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/dao"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/envoy/cache/builder/rls"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/event/bus"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/event/events"
	cfg "github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/configresources"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/entity"
	"google.golang.org/protobuf/encoding/protojson"
)

type globalSpec struct {
	Gateways    []string
	Exists      *bool
	Overridden  bool
	TypedConfig map[string]any   `mapstructure:"typed_config"`
	RateLimits  []map[string]any `mapstructure:"rate_limits"`
	compiled    string
}

func (s *Service) GetGlobalRateLimitResource() cfg.Resource {
	return cfg.ResourceProto{
		GetKeyFunc: func() cfg.ResourceKey { return cfg.ResourceKey{APIVersion: "nc.core.mesh/v3", Kind: "GlobalRateLimit"} },
		GetDefFunc: func() cfg.ResourceDef {
			return cfg.ResourceDef{
				Type:             reflect.TypeOf(globalSpec{}),
				IsOverriddenByCR: func(_ context.Context, _ cfg.Metadata, v any) bool { return v.(*globalSpec).Overridden },
				Validate: func(_ context.Context, _ cfg.Metadata, v any) (bool, string) {
					if err := v.(*globalSpec).compile(); err != nil {
						return false, err.Error()
					}
					return true, ""
				},
				Handler: func(ctx context.Context, _ cfg.Metadata, v any) (any, error) {
					spec := v.(*globalSpec)
					return nil, s.applyGlobal(ctx, spec.Gateways[0], spec.compiled)
				},
			}
		},
	}
}

var serviceHost = regexp.MustCompile(`^rate-limiter[.][a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?[.]svc[.]cluster[.]local$`)

func (spec *globalSpec) compile() error {
	if len(spec.Gateways) != 1 || (spec.Gateways[0] != domain.PublicGateway && spec.Gateways[0] != domain.PrivateGateway) {
		return fmt.Errorf("gateways must contain exactly one public or private gateway service")
	}
	if spec.Exists != nil && !*spec.Exists {
		return nil
	}
	if len(spec.RateLimits) == 0 {
		return fmt.Errorf("rate_limits must contain descriptor actions")
	}
	// Put the virtual-host actions on the global filter so local route keys cannot override them.
	fields := map[string]any{"rate_limits": spec.RateLimits}
	for k, v := range spec.TypedConfig {
		switch k {
		case "@type":
			if v != "type.googleapis.com/envoy.extensions.filters.http.ratelimit.v3.RateLimit" {
				return fmt.Errorf("invalid rate limit filter type")
			}
		case "domain", "failure_mode_deny", "status_on_error", "timeout", "enable_x_ratelimit_headers",
			"rate_limited_status", "rate_limited_as_resource_exhausted", "stat_prefix",
			"filter_enabled", "filter_enforced", "rate_limit_service":
			fields[k] = v
		default:
			return fmt.Errorf("unsupported typed_config field %q", k)
		}
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	filter, err := rls.Decode(string(raw))
	if err != nil {
		return err
	}
	if err = filter.ValidateAll(); err != nil {
		return err
	}
	if filter.Domain == "" || filter.Timeout.AsDuration() <= 0 {
		return fmt.Errorf("a domain and a positive timeout are required")
	}
	service := filter.GetRateLimitService()
	grpc := service.GetGrpcService().GetEnvoyGrpc()
	if service.GetTransportApiVersion() != core.ApiVersion_V3 || grpc == nil || !serviceHost.MatchString(grpc.Authority) || grpc.ClusterName != "outbound|9000||"+grpc.Authority {
		return fmt.Errorf("expected a v3 Envoy gRPC rate-limiter cluster outbound|9000||<authority>")
	}
	for _, limit := range filter.RateLimits {
		for _, action := range limit.Actions {
			if action.GetRequestHeaders() == nil {
				return fmt.Errorf("only request_headers descriptor actions are supported")
			}
		}
	}
	grpc.ClusterName = rls.ClusterName
	encoded, err := protojson.Marshal(filter)
	if err != nil {
		return err
	}
	spec.compiled = string(encoded)
	return nil
}

func (s *Service) applyGlobal(ctx context.Context, gateway, config string) error {
	changes, err := s.dao.WithWTx(func(repo dao.Repository) error {
		existing, err := repo.FindNodeGroupByName(gateway)
		if err != nil {
			return err
		}
		group := domain.NodeGroup{Name: gateway}
		if existing != nil {
			group = *existing
		}
		if group.GlobalRateLimit == config {
			return nil
		}
		if config != "" {
			if err := checkGatewayLocalLimits(repo, gateway); err != nil {
				return err
			}
		}
		group.GlobalRateLimit = config
		if err = repo.SaveNodeGroup(&group); err != nil {
			return err
		}
		return s.entityService.GenerateEnvoyEntityVersions(ctx, repo, gateway, domain.ListenerTable, domain.ClusterTable)
	})
	if err != nil || len(changes) == 0 {
		return err
	}
	return s.bus.Publish(bus.TopicChanges, events.NewChangeEventByNodeGroup(gateway, changes))
}

func checkGatewayLocalLimits(repo dao.Repository, gateway string) error {
	configs, err := repo.FindRouteConfigsByNodeGroupId(gateway)
	if err != nil {
		return err
	}
	for _, config := range configs {
		hosts, err := repo.FindVirtualHostsByRouteConfigurationId(config.Id)
		if err != nil {
			return err
		}
		for _, host := range hosts {
			routes, err := repo.FindRoutesByVirtualHostId(host.Id)
			if err != nil {
				return err
			}
			if err = entity.CheckLocalLimits(repo, gateway, host.RateLimitId, routes); err != nil {
				return err
			}
		}
	}
	return nil
}
