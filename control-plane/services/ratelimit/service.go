package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/dao"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/event/bus"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/event/events"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/restcontrollers/dto"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/services/entity"
	"github.com/netcracker/qubership-core-lib-go/v3/logging"
)

var (
	logger logging.Logger
)

func init() {
	logger = logging.GetLogger("services/ratelimit")
}

type Service struct {
	dao           dao.Dao
	bus           bus.BusPublisher
	entityService *entity.Service
}

func NewService(dao dao.Dao, bus bus.BusPublisher, entityService *entity.Service) *Service {
	return &Service{dao: dao, bus: bus, entityService: entityService}
}

func (s *Service) GetRateLimits(ctx context.Context) ([]dto.RateLimit, error) {
	logger.DebugC(ctx, "Getting all rate limit configurations")
	rateLimits, err := s.dao.FindAllRateLimits()
	if err != nil {
		logger.ErrorC(ctx, "Failed to load all rate limits using DAO:\n %v", err)
		return nil, err
	}
	result := make([]dto.RateLimit, 0, len(rateLimits))
	for _, rateLimit := range rateLimits {
		result = append(result, dto.ConvertRateLimitToDTO(rateLimit))
	}
	return result, nil
}

func (s *Service) SaveRateLimit(ctx context.Context, rateLimit *dto.RateLimit) error {
	logger.InfoC(ctx, "Applying rate limit configuration: %+v", *rateLimit)
	rateLimitToSave := dto.ConvertRateLimitToDomain(rateLimit)
	if rateLimitToSave.LimitRequestsPerSecond <= 0 {
		return s.deleteRateLimit(ctx, rateLimitToSave)
	}
	return s.saveRateLimit(ctx, rateLimitToSave)
}

func (s *Service) DeleteRateLimit(ctx context.Context, rateLimit *dto.RateLimit) error {
	logger.InfoC(ctx, "Applying rate limit configuration: %+v", *rateLimit)
	rateLimitToDelete := dto.ConvertRateLimitToDomain(rateLimit)
	return s.deleteRateLimit(ctx, rateLimitToDelete)
}

func (s *Service) saveRateLimit(ctx context.Context, rateLimit *domain.RateLimit) error {
	logger.InfoC(ctx, "Saving rate limit configuration %+v", *rateLimit)
	return s.applyRateLimit(ctx, rateLimit, func(repo dao.Repository, gateways []string) error {
		for _, gateway := range gateways {
			group, err := repo.FindNodeGroupByName(gateway)
			if err != nil {
				logger.ErrorC(ctx, "Failed to load node group %s for rate limit config %s using DAO:\n %v", gateway, rateLimit.Name, err)
				return err
			}
			if group != nil && group.GlobalRateLimit != "" {
				return entity.RateLimitConflict(gateway, rateLimit.Name)
			}
		}
		if err := repo.SaveRateLimit(rateLimit); err != nil {
			logger.ErrorC(ctx, "Could not save rate limit configuration using DAO:\n %v", err)
			return err
		}
		return nil
	})
}

func (s *Service) deleteRateLimit(ctx context.Context, rateLimit *domain.RateLimit) error {
	logger.InfoC(ctx, "Deleting rate limit configuration %+v", *rateLimit)
	return s.applyRateLimit(ctx, rateLimit, func(repo dao.Repository, _ []string) error {
		if err := repo.DeleteRateLimitByNameAndPriority(rateLimit.Name, rateLimit.Priority); err != nil {
			logger.ErrorC(ctx, "Could not delete rate limit configuration using DAO:\n %v", err)
			return err
		}
		return nil
	})
}

func (s *Service) applyRateLimit(ctx context.Context, rateLimit *domain.RateLimit, applyFunc func(dao.Repository, []string) error) error {
	changes, err := s.dao.WithWTx(func(repo dao.Repository) error {
		gateways, err := affectedGateways(ctx, repo, rateLimit.Name)
		if err != nil {
			return err
		}
		if err := applyFunc(repo, gateways); err != nil {
			return err
		}
		logger.DebugC(ctx, "Updating node groups with rate limit configuration %s", rateLimit.Name)
		for _, gateway := range gateways {
			if err := s.entityService.GenerateEnvoyEntityVersions(ctx, repo, gateway, domain.RouteConfigurationTable); err != nil {
				logger.ErrorC(ctx, "Failed to update route config connected to rate limit config %s using DAO:\n %v", rateLimit.Name, err)
				return err
			}
		}
		return nil
	})
	if err == nil {
		if len(changes) > 1 { // there is at least one route config using this rate limit
			event := events.NewMultipleChangeEvent(changes)
			if err := s.bus.Publish(bus.TopicMultipleChanges, event); err != nil {
				logger.ErrorC(ctx, "Failed to send event on 'multiple-change' topic during rate limit apply:\n %v", err)
				return err
			}
		}
		logger.InfoC(ctx, "Rate limit configuration %+v was applied successfully", *rateLimit)
		return nil
	} else {
		logger.ErrorC(ctx, "WTx failed during rate limit apply:\n %v", err)
		return err
	}
}

func affectedGateways(ctx context.Context, repo dao.Repository, rateLimitName string) ([]string, error) {
	routes, err := repo.FindRoutesByRateLimit(rateLimitName)
	if err != nil {
		logger.ErrorC(ctx, "Failed to load routes connected to rate limit config %s using DAO:\n %v", rateLimitName, err)
		return nil, err
	}
	hostsByRoute := make(map[int32]bool)
	for _, route := range routes {
		hostsByRoute[route.VirtualHostId] = true
	}

	hosts, err := repo.FindAllVirtualHosts()
	if err != nil {
		logger.ErrorC(ctx, "Failed to load all virtual hosts using DAO:\n %v", err)
		return nil, err
	}
	seenConfigs := make(map[int32]bool)
	seenGateways := make(map[string]bool)
	var gateways []string
	for _, host := range hosts {
		if host.RateLimitId != rateLimitName && !hostsByRoute[host.Id] {
			continue
		}
		id := host.RouteConfigurationId
		if seenConfigs[id] {
			continue
		}
		seenConfigs[id] = true
		config, err := repo.FindRouteConfigById(id)
		if err != nil {
			logger.ErrorC(ctx, "Failed to load route config connected to rate limit config %s using DAO:\n %v", rateLimitName, err)
			return nil, err
		}
		if config == nil {
			return nil, fmt.Errorf("route configuration %d for virtual host %q not found", id, host.Name)
		}
		if !seenGateways[config.NodeGroupId] {
			seenGateways[config.NodeGroupId] = true
			gateways = append(gateways, config.NodeGroupId)
		}
	}
	return gateways, nil
}

func (s *Service) ValidateRequest(requestBody dto.RateLimit) error {
	if isValid, msg := s.GetRateLimitResource().Validate(requestBody); !isValid {
		return errors.New(msg)
	}
	return nil
}

func (s *Service) GetRateLimitResource() *rateLimitResource {
	return &rateLimitResource{service: s}
}
