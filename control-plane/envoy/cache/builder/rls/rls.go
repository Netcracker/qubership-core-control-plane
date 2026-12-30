// Package rls builds the gateway resources for the external rate limit service.
package rls

import (
	"time"

	cluster "github.com/envoyproxy/go-control-plane/envoy/config/cluster/v3"
	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	endpoint "github.com/envoyproxy/go-control-plane/envoy/config/endpoint/v3"
	ratelimit "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ratelimit/v3"
	hcm "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/network/http_connection_manager/v3"
	upstream "github.com/envoyproxy/go-control-plane/envoy/extensions/upstreams/http/v3"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/dns"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
)

const ClusterName = "qubership_global_rate_limit"

func Cluster(host string) (*cluster.Cluster, error) {
	options, err := anypb.New(&upstream.HttpProtocolOptions{
		UpstreamProtocolOptions: &upstream.HttpProtocolOptions_ExplicitHttpConfig_{
			ExplicitHttpConfig: &upstream.HttpProtocolOptions_ExplicitHttpConfig{
				ProtocolConfig: &upstream.HttpProtocolOptions_ExplicitHttpConfig_Http2ProtocolOptions{
					Http2ProtocolOptions: &core.Http2ProtocolOptions{},
				},
			},
		},
	})
	if err != nil {
		return nil, err
	}
	address := &core.SocketAddress{Address: host, PortSpecifier: &core.SocketAddress_PortValue{PortValue: 9000}}
	target := &endpoint.Endpoint{Address: &core.Address{Address: &core.Address_SocketAddress{SocketAddress: address}}}
	return &cluster.Cluster{
		Name:                          ClusterName,
		ClusterDiscoveryType:          &cluster.Cluster_Type{Type: cluster.Cluster_STRICT_DNS},
		DnsLookupFamily:               dns.DefaultLookupFamily.Get(),
		ConnectTimeout:                durationpb.New(time.Second),
		TypedExtensionProtocolOptions: map[string]*anypb.Any{"envoy.extensions.upstreams.http.v3.HttpProtocolOptions": options},
		LoadAssignment: &endpoint.ClusterLoadAssignment{
			ClusterName: ClusterName,
			Endpoints: []*endpoint.LocalityLbEndpoints{{LbEndpoints: []*endpoint.LbEndpoint{{
				HostIdentifier: &endpoint.LbEndpoint_Endpoint{Endpoint: target},
			}}}},
		},
	}, nil
}

func Decode(raw string) (*ratelimit.RateLimit, error) {
	config := &ratelimit.RateLimit{}
	if err := protojson.Unmarshal([]byte(raw), config); err != nil {
		return nil, err
	}
	return config, nil
}

func Filter(raw string) (*hcm.HttpFilter, error) {
	config, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	typed, err := anypb.New(config)
	if err != nil {
		return nil, err
	}
	return &hcm.HttpFilter{Name: "envoy.filters.http.ratelimit", ConfigType: &hcm.HttpFilter_TypedConfig{TypedConfig: typed}}, nil
}
