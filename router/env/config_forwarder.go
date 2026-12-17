/*
	Copyright NetFoundry Inc.

	Licensed under the Apache License, Version 2.0 (the "License");
	you may not use this file except in compliance with the License.
	You may obtain a copy of the License at

	https://www.apache.org/licenses/LICENSE-2.0

	Unless required by applicable law or agreed to in writing, software
	distributed under the License is distributed on an "AS IS" BASIS,
	WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
	See the License for the specific language governing permissions and
	limitations under the License.
*/

package env

import (
	"time"

	"github.com/pkg/errors"
)

const (
	// DefaultRxPoolQueueLength and DefaultRxPoolWorkerCount size the pool for work lifted off a control
	// channel's receive goroutine. The queue is generous because the work arrives in bursts, one per
	// controller reconnect, while the worker count stays modest since the work is per control channel and
	// there are only ever a handful of those.
	DefaultRxPoolQueueLength = 1024
	DefaultRxPoolWorkerCount = 16

	DefaultXgressCloseCheckInterval = 5 * time.Second
	DefaultXgressDialDwellTime      = 0
	DefaultFaultTxInterval          = 15 * time.Second

	// DefaultEndpointFaultRetention is how long the router keeps retrying an unsent circuit
	// endpoint fault before giving up on it. Configured as a positive duration, such as '5m'.
	// Retention bounds the memory held while a controller is unreachable, since a fault outlives
	// the circuit it refers to: the set grows with the teardown rate for as long as the outage
	// lasts. A fault given up on leaves the controller holding the circuit unless the fault from
	// its other end, or the controller's cleanup when this router disconnects, removes it. A
	// circuit with both ends on this router has neither, and stays until the service's max idle
	// time removes it, if one is set.
	DefaultEndpointFaultRetention      = 5 * time.Minute
	DefaultIdleTxInterval              = 60 * time.Second
	DefaultIdleCircuitTimeout          = 60 * time.Second
	DefaultXgressDialWorkerQueueLength = 1000
	MinXgressDialWorkerQueueLength     = 1
	MaxXgressDialWorkerQueueLength     = 10000
	DefaultXgressDialWorkerCount       = 128
	MinXgressDialWorkerCount           = 1
	MaxXgressDialWorkerCount           = 10000

	DefaultLinkDialQueueLength   = 1000
	MinLinkDialWorkerQueueLength = 1
	MaxLinkDialWorkerQueueLength = 10000
	DefaultLinkDialWorkerCount   = 32
	MinLinkDialWorkerCount       = 1
	MaxLinkDialWorkerCount       = 10000

	DefaultRateLimiterQueueLength   = 5000
	MinRateLimiterWorkerQueueLength = 1
	MaxRateLimiterWorkerQueueLength = 50000
	DefaultRateLimiterWorkerCount   = 15
	MinRateLimiterWorkerCount       = 1
	MaxRateLimiterWorkerCount       = 10000

	DefaultUnresponsiveLinkTimeout = time.Minute
	MinUnresponsiveLinkTimeout     = 5 * time.Second
)

type ForwarderOptions struct {
	EndpointFaultRetention   time.Duration
	FaultTxInterval          time.Duration
	IdleCircuitTimeout       time.Duration
	IdleTxInterval           time.Duration
	LinkDial                 WorkerPoolOptions
	RateLimiter              WorkerPoolOptions
	UnresponsiveLinkTimeout  time.Duration
	XgressCloseCheckInterval time.Duration
	XgressDial               WorkerPoolOptions
	XgressDialDwellTime      time.Duration
}

type WorkerPoolOptions struct {
	QueueLength uint16
	WorkerCount uint16
}

func DefaultForwarderOptions() *ForwarderOptions {
	return &ForwarderOptions{
		EndpointFaultRetention: DefaultEndpointFaultRetention,
		FaultTxInterval:        DefaultFaultTxInterval,
		IdleCircuitTimeout:     DefaultIdleCircuitTimeout,
		IdleTxInterval:         DefaultIdleTxInterval,
		LinkDial: WorkerPoolOptions{
			QueueLength: DefaultLinkDialQueueLength,
			WorkerCount: DefaultLinkDialWorkerCount,
		},
		RateLimiter: WorkerPoolOptions{
			QueueLength: DefaultRateLimiterQueueLength,
			WorkerCount: DefaultRateLimiterWorkerCount,
		},
		UnresponsiveLinkTimeout:  DefaultUnresponsiveLinkTimeout,
		XgressCloseCheckInterval: DefaultXgressCloseCheckInterval,
		XgressDial: WorkerPoolOptions{
			QueueLength: DefaultXgressDialWorkerQueueLength,
			WorkerCount: DefaultXgressDialWorkerCount,
		},
		XgressDialDwellTime: DefaultXgressDialDwellTime,
	}
}

func LoadForwarderOptions(src map[interface{}]interface{}) (*ForwarderOptions, error) {
	options := DefaultForwarderOptions()

	if value, found := src["endpointFaultRetention"]; found {
		val, ok := value.(string)
		if !ok {
			return nil, errors.New("invalid value for 'endpointFaultRetention', expected a duration, such as '5m'")
		}

		var err error
		if options.EndpointFaultRetention, err = time.ParseDuration(val); err != nil {
			return nil, errors.Wrap(err, "invalid value for 'endpointFaultRetention'")
		}

		if options.EndpointFaultRetention <= 0 {
			return nil, errors.Errorf("invalid duration %v for 'endpointFaultRetention', must be > 0", options.EndpointFaultRetention)
		}
	}

	if value, found := src["faultTxInterval"]; found {
		if val, ok := value.(int); ok {
			options.FaultTxInterval = time.Duration(val) * time.Millisecond
		} else {
			return nil, errors.New("invalid value for 'faultTxInterval'")
		}
	}

	if value, found := src["idleCircuitTimeout"]; found {
		if val, ok := value.(int); ok {
			options.IdleCircuitTimeout = time.Duration(val) * time.Millisecond
		} else {
			return nil, errors.New("invalid value for 'idleCircuitTimeout'")
		}
	}

	if value, found := src["idleTxInterval"]; found {
		if val, ok := value.(int); ok {
			options.IdleTxInterval = time.Duration(val) * time.Millisecond
		} else {
			return nil, errors.New("invalid value for 'idleTxInterval'")
		}
	}

	if value, found := src["linkDialQueueLength"]; found {
		if length, ok := value.(int); ok {
			if length < MinLinkDialWorkerQueueLength || length > MaxLinkDialWorkerQueueLength {
				return nil, errors.Errorf("invalid value for 'linkDialQueueLength', expected integer between %v and %v", MinLinkDialWorkerQueueLength, MaxLinkDialWorkerQueueLength)
			}
			options.LinkDial.QueueLength = uint16(length)
		} else {
			return nil, errors.Errorf("invalid value for 'linkDialQueueLength', expected integer between %v and %v", MinLinkDialWorkerQueueLength, MaxLinkDialWorkerQueueLength)
		}
	}

	if value, found := src["linkDialWorkerCount"]; found {
		if workers, ok := value.(int); ok {
			if workers <= MinLinkDialWorkerCount || workers > MaxLinkDialWorkerCount {
				return nil, errors.Errorf("invalid value for 'linkDialWorkerCount', expected integer between %v and %v", MinLinkDialWorkerCount, MaxLinkDialWorkerCount)
			}
			options.LinkDial.WorkerCount = uint16(workers)
		} else {
			return nil, errors.Errorf("invalid value for 'linkDialWorkerCount', expected integer between %v and %v", MinLinkDialWorkerCount, MaxLinkDialWorkerCount)
		}
	}

	if value, found := src["rateLimitedQueueLength"]; found {
		if length, ok := value.(int); ok {
			if length < MinRateLimiterWorkerQueueLength || length > MaxRateLimiterWorkerQueueLength {
				return nil, errors.Errorf("invalid value for 'rateLimitedQueueLength', expected integer between %v and %v", MinRateLimiterWorkerQueueLength, MaxRateLimiterWorkerQueueLength)
			}
			options.RateLimiter.QueueLength = uint16(length)
		} else {
			return nil, errors.Errorf("invalid value for 'rateLimitedQueueLength', expected integer between %v and %v", MinRateLimiterWorkerQueueLength, MaxRateLimiterWorkerQueueLength)
		}
	}

	if value, found := src["rateLimitedWorkerCount"]; found {
		if workers, ok := value.(int); ok {
			if workers <= MinRateLimiterWorkerCount || workers > MaxRateLimiterWorkerCount {
				return nil, errors.Errorf("invalid value for 'rateLimitedWorkerCount', expected integer between %v and %v", MinRateLimiterWorkerCount, MaxRateLimiterWorkerCount)
			}
			options.RateLimiter.WorkerCount = uint16(workers)
		} else {
			return nil, errors.Errorf("invalid value for 'rateLimitedWorkerCount', expected integer between %v and %v", MinRateLimiterWorkerCount, MaxRateLimiterWorkerCount)
		}
	}

	if value, found := src["unresponsiveLinkTimeout"]; found {
		if val, ok := value.(string); ok {
			if d, err := time.ParseDuration(val); err != nil {
				return nil, errors.Wrapf(err, "failed to parse duration [%s] for 'unresponsiveLinkTimeout'", val)
			} else {
				options.UnresponsiveLinkTimeout = d
			}
		} else if val, ok := value.(int); ok {
			options.UnresponsiveLinkTimeout = time.Duration(val) * time.Millisecond
		} else {
			return nil, errors.New("invalid value for 'latencyProbeInterval'")
		}

		if options.UnresponsiveLinkTimeout < MinUnresponsiveLinkTimeout {
			return nil, errors.Errorf("invalid duration %v for 'unresponsiveLinkTimeout', must be >= %v", options.UnresponsiveLinkTimeout, MinUnresponsiveLinkTimeout)
		}
	}

	if value, found := src["xgressCloseCheckInterval"]; found {
		if val, ok := value.(int); ok {
			options.XgressCloseCheckInterval = time.Duration(val) * time.Millisecond
		} else {
			return nil, errors.New("invalid value for 'latencyProbeInterval'")
		}
	}

	if value, found := src["xgressDialDwellTime"]; found {
		if v, ok := value.(int); ok {
			options.XgressDialDwellTime = time.Duration(v) * time.Millisecond
		} else {
			return nil, errors.New("invalid value for 'xgressDialDwellTime'")
		}
	}

	if value, found := src["xgressDialQueueLength"]; found {
		if length, ok := value.(int); ok {
			if length < MinXgressDialWorkerQueueLength || length > MaxXgressDialWorkerQueueLength {
				return nil, errors.Errorf("invalid value for 'xgressDialQueueLength', expected integer between %v and %v", MinXgressDialWorkerQueueLength, MaxXgressDialWorkerQueueLength)
			}
			options.XgressDial.QueueLength = uint16(length)
		} else {
			return nil, errors.Errorf("invalid value for 'xgressDialQueueLength', expected integer between %v and %v", MinXgressDialWorkerQueueLength, MaxXgressDialWorkerQueueLength)
		}
	}

	if value, found := src["xgressDialWorkerCount"]; found {
		if workers, ok := value.(int); ok {
			if workers < MinXgressDialWorkerCount || workers > MaxXgressDialWorkerCount {
				return nil, errors.Errorf("invalid value for 'xgressDialWorkerCount', expected integer between %v and %v", MinXgressDialWorkerCount, MaxXgressDialWorkerCount)
			}
			options.XgressDial.WorkerCount = uint16(workers)
		} else {
			return nil, errors.Errorf("invalid value for 'xgressDialWorkerCount', expected integer between %v and %v", MinXgressDialWorkerCount, MaxXgressDialWorkerCount)
		}
	}

	return options, nil
}
