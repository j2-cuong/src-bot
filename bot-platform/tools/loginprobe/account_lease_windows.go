//go:build windows

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	"golang.org/x/sys/windows"
)

const processLeaseBrokerCount = 8

type processLease struct {
	broker    *processLeaseBroker
	name      string
	closeOnce sync.Once
	done      chan struct{}
	closeErr  error
}

type processLeaseBroker struct {
	requests chan processLeaseRequest
}

type processLeaseRequest struct {
	operation processLeaseOperation
	name      string
	response  chan processLeaseResponse
}

type processLeaseResponse struct {
	acquired bool
	err      error
}

type processLeaseOperation uint8

const (
	processLeaseAcquire processLeaseOperation = iota + 1
	processLeaseRelease
)

var (
	processLeaseBrokersOnce sync.Once
	processLeaseBrokers     [processLeaseBrokerCount]*processLeaseBroker
	processLeaseBrokerNext  atomic.Uint32
)

func acquireProcessLease(scope, identity string) (*processLease, bool, error) {
	name := processLeaseObjectName(scope, identity)
	broker := nextProcessLeaseBroker()
	response := broker.request(processLeaseAcquire, name)
	if response.err != nil || !response.acquired {
		return nil, false, response.err
	}
	return &processLease{
		broker: broker,
		name:   name,
		done:   make(chan struct{}),
	}, true, nil
}

func processLeaseObjectName(scope, identity string) string {
	digest := sha256.Sum256([]byte(scope + "\x00" + identity))
	return fmt.Sprintf("Global\\KiemThe-LoginProbe-%x", digest[:16])
}

func nextProcessLeaseBroker() *processLeaseBroker {
	processLeaseBrokersOnce.Do(func() {
		for index := range processLeaseBrokers {
			broker := &processLeaseBroker{requests: make(chan processLeaseRequest)}
			processLeaseBrokers[index] = broker
			go broker.run()
		}
	})
	index := processLeaseBrokerNext.Add(1) - 1
	return processLeaseBrokers[index%processLeaseBrokerCount]
}

func (broker *processLeaseBroker) request(operation processLeaseOperation, name string) processLeaseResponse {
	response := make(chan processLeaseResponse, 1)
	broker.requests <- processLeaseRequest{operation: operation, name: name, response: response}
	return <-response
}

// A small broker pool owns all named mutexes from fixed OS threads. Win32
// mutex ownership is thread-affine; the per-broker map also prevents recursive
// acquisition when two local leases happen to use the same broker thread.
func (broker *processLeaseBroker) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	held := make(map[string]windows.Handle)
	for request := range broker.requests {
		switch request.operation {
		case processLeaseAcquire:
			request.response <- acquireNamedProcessMutex(request.name, held)
		case processLeaseRelease:
			request.response <- releaseNamedProcessMutex(request.name, held)
		default:
			request.response <- processLeaseResponse{err: errors.New("unsupported process lease operation")}
		}
	}
}

func acquireNamedProcessMutex(name string, held map[string]windows.Handle) processLeaseResponse {
	if _, exists := held[name]; exists {
		return processLeaseResponse{}
	}
	encodedName, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return processLeaseResponse{err: err}
	}
	handle, err := windows.CreateMutex(nil, false, encodedName)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return processLeaseResponse{err: err}
	}
	if handle == 0 {
		return processLeaseResponse{err: errors.New("CreateMutex returned an invalid handle")}
	}
	result, waitErr := windows.WaitForSingleObject(handle, 0)
	if waitErr != nil {
		_ = windows.CloseHandle(handle)
		return processLeaseResponse{err: waitErr}
	}
	if result != windows.WAIT_OBJECT_0 && result != windows.WAIT_ABANDONED {
		_ = windows.CloseHandle(handle)
		return processLeaseResponse{}
	}
	held[name] = handle
	return processLeaseResponse{acquired: true}
}

func releaseNamedProcessMutex(name string, held map[string]windows.Handle) processLeaseResponse {
	handle, exists := held[name]
	if !exists {
		return processLeaseResponse{err: errors.New("process lease is not owned by this broker")}
	}
	delete(held, name)
	releaseErr := windows.ReleaseMutex(handle)
	closeErr := windows.CloseHandle(handle)
	if releaseErr != nil {
		return processLeaseResponse{err: releaseErr}
	}
	return processLeaseResponse{err: closeErr}
}

func (lease *processLease) Close() error {
	if lease == nil || lease.broker == nil {
		return nil
	}
	lease.closeOnce.Do(func() {
		lease.closeErr = lease.broker.request(processLeaseRelease, lease.name).err
		close(lease.done)
	})
	<-lease.done
	return lease.closeErr
}

func processLeaseInUse(scope, identity string) bool {
	lease, acquired, err := acquireProcessLease(scope, identity)
	if err != nil || !acquired {
		return true
	}
	_ = lease.Close()
	return false
}
