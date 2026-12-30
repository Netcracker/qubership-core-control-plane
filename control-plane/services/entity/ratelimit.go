package entity

import (
	"fmt"

	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/dao"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/domain"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/errorcodes"
)

func RateLimitConflict(gateway, name string) error {
	return errorcodes.NewCpError(errorcodes.ValidationRequestError,
		fmt.Sprintf("gateway %q cannot use local RateLimit %q and GlobalRateLimit together", gateway, name), nil)
}

// CheckLocalLimits checks both stored and incoming route configurations against a
// global limit. References can be registered before the named limit exists.
func CheckLocalLimits(repo dao.Repository, gateway, hostLimit string, routes []*domain.Route) error {
	check := func(name string) error {
		if name == "" {
			return nil
		}
		limit, err := repo.FindRateLimitByNameWithHighestPriority(name)
		if err != nil {
			return err
		}
		if limit != nil {
			return RateLimitConflict(gateway, name)
		}
		return nil
	}
	if err := check(hostLimit); err != nil {
		return err
	}
	for _, route := range routes {
		if err := check(route.RateLimitId); err != nil {
			return err
		}
	}
	return nil
}
