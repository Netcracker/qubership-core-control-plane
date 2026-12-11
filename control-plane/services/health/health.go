package health

import (
	"bytes"
	"fmt"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/clustering"
	"github.com/netcracker/qubership-core-control-plane/control-plane/v2/com9n"
	"github.com/netcracker/qubership-core-lib-go/v3/logging"
	"sync"
	"time"
)

var log = logging.GetLogger("health")

// defaultReceiverGracePeriod is how long a Slave may stay without a running receiver before liveness fails.
const defaultReceiverGracePeriod = 3 * time.Minute

type HealthService struct {
	com9nCfg com9n.IConfigurator
	// receiverGracePeriod is how long a Slave may stay without a running receiver before liveness fails
	receiverGracePeriod time.Duration
	// livenessMu serializes the receiver observation in CheckLiveness with the updates of
	// receiverMissingSince/receiverMissingLogged, so a concurrent probe cannot clear the timer
	// between another probe's initialization and its read.
	livenessMu sync.Mutex
	// receiverMissingSince is the time since which the probe sees a Slave without a running
	// receiver, the zero time if it does not. Accessed under livenessMu.
	receiverMissingSince time.Time
	// receiverMissingLogged is set when the grace period was crossed and reported in the log, so that
	// the repeated probes do not repeat the message. It is cleared together with receiverMissingSince.
	// Accessed under livenessMu.
	receiverMissingLogged bool
}

func NewHealthService(com9nCfg com9n.IConfigurator) *HealthService {
	return &HealthService{
		com9nCfg:            com9nCfg,
		receiverGracePeriod: defaultReceiverGracePeriod,
	}
}

//swagger:model Readiness
type Readiness struct {
	Status  ReadyStatus
	Role    clustering.Role
	Details string `json:",omitempty"`
}

//swagger:model Health
type Health struct {
	Status  HealthStatus
	Role    clustering.Role
	Details string   `json:",omitempty"`
	Errors  []string `json:",omitempty"`
}

type HealthStatus int
type ReadyStatus int

const (
	Up HealthStatus = iota
	Problem
)

const (
	Ready ReadyStatus = iota
	NotReady
)

func (s HealthStatus) String() string {
	switch s {
	case Up:
		return "UP"
	case Problem:
		return "PROBLEM"
	default:
		return fmt.Sprintf("%d", int(s))
	}
}

func (s ReadyStatus) String() string {
	switch s {
	case Ready:
		return "READY"
	case NotReady:
		return "NOT_READY"
	default:
		return fmt.Sprintf("%d", int(s))
	}
}

func (s HealthStatus) MarshalJSON() ([]byte, error) {
	buffer := bytes.NewBufferString(`"`)
	buffer.WriteString(s.String())
	buffer.WriteString(`"`)
	return buffer.Bytes(), nil
}

func (s ReadyStatus) MarshalJSON() ([]byte, error) {
	buffer := bytes.NewBufferString(`"`)
	buffer.WriteString(s.String())
	buffer.WriteString(`"`)
	return buffer.Bytes(), nil
}

func (s *HealthService) CheckReadiness() Readiness {
	nodeState := clustering.CurrentNodeState.GetRole()

	switch nodeState {
	case clustering.Master:
		if clustering.CurrentNodeState.IsMasterReady() || clustering.CurrentNodeState.IsMasterHasLoadedData() {
			return Readiness{Status: Ready, Role: nodeState}
		} else {
			return Readiness{Status: NotReady, Role: nodeState, Details: "Master is not ready to serve requests"}
		}
	case clustering.Slave:
		if s.com9nCfg.IsReceiverStarted() {
			return Readiness{Status: Ready, Role: nodeState}
		} else {
			return Readiness{Status: NotReady, Role: nodeState, Details: "Receiver data from master is not active"}
		}
	case clustering.Phantom:
		return Readiness{Status: Ready, Role: nodeState}
	default:
		return Readiness{Status: NotReady, Role: nodeState, Details: fmt.Sprintf("Unknown state of node: %v", nodeState)}
	}
}

func (s *HealthService) CheckLiveness() Health {
	fatalErrors := clustering.GetFatalErrorsExceptInitErrors()
	if len(fatalErrors) > 0 {
		strErrs := make([]string, 0, len(fatalErrors))
		for _, strErr := range fatalErrors {
			strErrs = append(strErrs, strErr.Error())
		}
		return Health{Status: Problem, Errors: strErrs, Role: clustering.CurrentNodeState.GetRole()}
	}
	role := clustering.CurrentNodeState.GetRole()
	// the receiver observation and the timer update are one serialized unit: between
	// IsReceiverStarted and the read of receiverMissingSince no other probe may clear the timer,
	// otherwise the elapsed time would be computed from the zero time
	s.livenessMu.Lock()
	defer s.livenessMu.Unlock()
	if role == clustering.Slave && s.com9nCfg != nil && !s.com9nCfg.IsReceiverStarted() {
		if s.receiverMissingSince.IsZero() {
			s.receiverMissingSince = time.Now()
		}
		if missing := time.Since(s.receiverMissingSince); missing > s.receiverGracePeriod {
			if !s.receiverMissingLogged {
				s.receiverMissingLogged = true
				log.Errorf("Slave has no running receiver of master data for %v, liveness probe fails", missing)
			}
			return Health{Status: Problem, Role: role, Details: "Receiver data from master is not active"}
		}
	} else {
		s.receiverMissingSince = time.Time{}
		s.receiverMissingLogged = false
	}
	return Health{Status: Up, Role: role}
}
