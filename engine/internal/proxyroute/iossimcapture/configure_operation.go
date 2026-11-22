package iossimcapture

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"

	"dev.vilox/engine/internal/providers"
)

var ErrConfigurePending = errors.New("IOS_SIMULATOR_CAPTURE_CONFIGURE_PENDING")

// A launch failure before Start created any child is the only local error
// that proves no writer was dispatched. Later failures keep the original intent.
type ConfigureLaunchError struct{ Cause error }

func (e *ConfigureLaunchError) Error() string { return "IOS_SIMULATOR_CAPTURE_CONFIGURE_LAUNCH_FAILED" }
func (e *ConfigureLaunchError) Unwrap() error { return e.Cause }

// ConfigureAdmissionError proves the exact child was created and identified,
// but its owner rejected admission before any request bytes entered stdin.
type ConfigureAdmissionError struct {
	Operation ConfigureOperation
	Cause     error
}

func (e *ConfigureAdmissionError) Error() string {
	return "IOS_SIMULATOR_CAPTURE_CONFIGURE_ADMISSION_FAILED"
}
func (e *ConfigureAdmissionError) Unwrap() error { return e.Cause }

// ConfigureOperation is the original owned writer, not permission to replay it.
// Its descriptor is stored with the capture intent before launch. The complete
// host process identity is stored before stdin releases any configuration.
type ConfigureOperation struct {
	Action            string
	Registry          RegistryIdentity
	ID                string
	ReceiptPath       string
	ConfigurationHash string
	BuildIdentity     string
	SessionID         string
	CaptureID         string
	Generation        string
	HostBoot          string
	Process           *providers.RuntimeProcessIdentity
}

type ConfigureReceipt struct {
	OperationAction                   string  `json:"operationAction"`
	Result                            *Status `json:"result,omitempty"`
	OperationID                       string  `json:"operationID"`
	ConfigurationHash                 string  `json:"configurationHash"`
	BuildIdentity                     string  `json:"buildIdentity"`
	SessionID                         string  `json:"sessionID"`
	CaptureID                         string  `json:"captureID"`
	Generation                        string  `json:"generation"`
	PID                               int     `json:"pid"`
	Stage                             string  `json:"stage"`
	Terminal                          bool    `json:"terminal"`
	Outcome                           string  `json:"outcome"`
	ErrorDomain                       string  `json:"errorDomain,omitempty"`
	ErrorCode                         int     `json:"errorCode,omitempty"`
	LastStage                         string  `json:"lastStage,omitempty"`
	ConnectionStatus                  *int    `json:"connectionStatus,omitempty"`
	ConnectionStatuses                []int   `json:"connectionStatuses,omitempty"`
	LastDisconnectErrorDomain         string  `json:"lastDisconnectErrorDomain,omitempty"`
	ManagerClass                      string  `json:"managerClass,omitempty"`
	TransparentPersistentTypeVerified bool    `json:"transparentPersistentTypeVerified,omitempty"`
	LastDisconnectErrorDescription    string  `json:"lastDisconnectErrorDescription,omitempty"`
	LastDisconnectErrorCode           int     `json:"lastDisconnectErrorCode,omitempty"`
}

type configureExit struct {
	Operation   ConfigureOperation
	ExitCode    int
	OutputError bool
}

type configureObserver struct {
	done chan struct{}
	err  error
}

var configureObservers = struct {
	sync.Mutex
	active map[string]*configureObserver
}{active: make(map[string]*configureObserver)}

type ConfigureObservation struct {
	Receipt              *ConfigureReceipt
	Exited               bool
	ExitCode             *int
	CancelRequested      bool
	BeforeEffectsFailure *ConfigureBeforeEffectsError
}

// The controller's checking_preferences prefix only reads configuration and
// extension metadata. Every save, connection start and provider IPC has a later
// durable stage. This proof additionally requires the exact writer's joined exit.
type ConfigureBeforeEffectsError struct {
	Domain string
	Code   int
}

func (e *ConfigureBeforeEffectsError) Error() string { return e.Domain }

func (c Component) NewRegistryOperation(root, id string, request RegistryRequest) (ConfigureOperation, error) {
	if err := request.validate(); err != nil {
		return ConfigureOperation{}, err
	}
	if request.OperationID != id || request.Action == "status" || request.Action == "operation-status" || request.Action == "checkpoint-status" {
		return ConfigureOperation{}, errors.New("HOST_CAPTURE_REGISTRY_WRITER_REQUIRED")
	}
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return ConfigureOperation{}, err
	}
	data, err := json.Marshal(request)
	if err != nil {
		return ConfigureOperation{}, err
	}
	hash := sha256.Sum256(data)
	directory := filepath.Join(root, "ios-simulator-capture", "operations", id)
	if err = os.MkdirAll(directory, 0700); err != nil {
		return ConfigureOperation{}, err
	}
	return ConfigureOperation{Action: request.Action, Registry: request.Registry, ID: id, ReceiptPath: filepath.Join(directory, "receipt.json"), ConfigurationHash: hex.EncodeToString(hash[:]), BuildIdentity: c.Identity, SessionID: request.SessionID, CaptureID: request.CaptureID, Generation: request.Generation, HostBoot: boot}, nil
}

// Same fsync/rename/directory-fsync boundary as the existing proxy-preferences
// transaction journal. No secret configuration is written to these receipts.
func writeConfigureReceipt(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".receipt-")
	if err != nil {
		return err
	}
	temporary := f.Name()
	defer os.Remove(temporary)
	if _, err = f.Write(data); err != nil {
		return errors.Join(err, f.Close())
	}
	if err = f.Sync(); err != nil {
		return errors.Join(err, f.Close())
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(temporary, path); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

// LaunchRegistry returns after dispatch. As with iospreparation transactions,
// the child has no RPC timeout: human permission may outlive the requesting RPC.
// Wait owns/reaps that exact process and publishes exit only after outputs close.
// The child's provider IPC happens after this function returns, so a writer
// holds the host-wide provider IPC token until its child is reaped. A bootstrap
// writer takes no token: it may wait for human authorization before its first
// IPC, no entry of its registry exists for a read to reach the provider with,
// and the registry gate admits no other writer.
func (c Component) LaunchRegistry(ctx context.Context, request RegistryRequest, operation ConfigureOperation, admit func(ConfigureOperation) error) error {
	if err := c.validate(ctx); err != nil {
		return &ConfigureLaunchError{Cause: err}
	}
	data, err := json.Marshal(request)
	if err != nil {
		return &ConfigureLaunchError{Cause: err}
	}
	hash := sha256.Sum256(data)
	if hex.EncodeToString(hash[:]) != operation.ConfigurationHash || operation.BuildIdentity != c.Identity || request.OperationID != operation.ID || request.Action != operation.Action || request.Registry != operation.Registry {
		return &ConfigureLaunchError{Cause: errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_OWNER_CHANGED")}
	}
	command := exec.Command(c.Executable, HostMode, "registry-operation", operation.ReceiptPath, operation.ID, operation.ConfigurationHash)
	if !request.Bootstrap {
		if err = acquireProviderIPC(ctx); err != nil {
			return &ConfigureLaunchError{Cause: err}
		}
	}
	input, err := command.StdinPipe()
	if err != nil {
		releaseWriterIPC(request)
		return &ConfigureLaunchError{Cause: err}
	}
	// Controller stages and terminal results go to the fsynced receipt. Output is
	// retained separately, never folded into public errors (it may contain OS data).
	stdout, err := os.OpenFile(operation.ReceiptPath+".stdout", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		releaseWriterIPC(request)
		return &ConfigureLaunchError{Cause: errors.Join(err, input.Close())}
	}
	stderr, err := os.OpenFile(operation.ReceiptPath+".stderr", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		releaseWriterIPC(request)
		return &ConfigureLaunchError{Cause: errors.Join(err, input.Close(), stdout.Close())}
	}
	command.Stdout, command.Stderr = stdout, stderr
	if err = command.Start(); err != nil {
		releaseWriterIPC(request)
		return &ConfigureLaunchError{Cause: errors.Join(err, input.Close(), stdout.Close(), stderr.Close())}
	}
	identity, alive, identityErr := providers.ReadRuntimeProcess(command.Process.Pid)
	executable, pathErr := filepath.EvalSymlinks(c.Executable)
	identityErr = errors.Join(identityErr, pathErr)
	if identityErr == nil && (!alive || identity.Executable != executable || identity.UID != os.Getuid()) {
		identityErr = errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_PROCESS_UNCONFIRMED")
	}
	if identityErr == nil {
		operation.Process = &identity
		if err = admit(operation); err != nil {
			identityErr = &ConfigureAdmissionError{Operation: operation, Cause: err}
		}
	}
	// Even an admission failure has a supervised exit. Closing its still-empty
	// stdin prevents that child from reaching load/save preferences.
	observer := &configureObserver{done: make(chan struct{})}
	configureObservers.Lock()
	configureObservers.active[operation.ID] = observer
	configureObservers.Unlock()
	go func() {
		waitErr := command.Wait()
		releaseWriterIPC(request)
		code := -1
		if command.ProcessState != nil {
			code = command.ProcessState.ExitCode()
		}
		outputErr := errors.Join(stdout.Sync(), stderr.Sync(), stdout.Close(), stderr.Close())
		// Errors remain queryable. A failed exit receipt is never treated as exit
		// proof; ReadConfigure independently observes the retained process identity.
		exit := configureExit{Operation: operation, ExitCode: code}
		if waitErr != nil && code == 0 {
			exit.ExitCode = -1
		}
		exit.OutputError = outputErr != nil
		receiptErr := writeConfigureReceipt(operation.ReceiptPath+".exit", exit)
		configureObservers.Lock()
		observer.err = receiptErr
		close(observer.done)
		if receiptErr == nil {
			delete(configureObservers.active, operation.ID)
		}
		configureObservers.Unlock()
	}()
	if identityErr != nil {
		return errors.Join(identityErr, input.Close())
	}
	_, writeErr := input.Write(data)
	return errors.Join(writeErr, input.Close())
}

func (c Component) ReadConfigure(operation ConfigureOperation) (ConfigureObservation, error) {
	var observation ConfigureObservation
	configureObservers.Lock()
	observer := configureObservers.active[operation.ID]
	var observerErr error
	if observer != nil {
		observerErr = observer.err
	}
	configureObservers.Unlock()
	if observerErr != nil {
		return observation, observerErr
	}
	if operation.BuildIdentity != c.Identity {
		return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_OWNER_CHANGED")
	}
	raw, err := os.ReadFile(operation.ReceiptPath)
	if err == nil {
		var receipt ConfigureReceipt
		if err = json.Unmarshal(raw, &receipt); err != nil {
			return observation, err
		}
		if receipt.OperationAction != operation.Action || receipt.OperationID != operation.ID || receipt.ConfigurationHash != operation.ConfigurationHash || receipt.BuildIdentity != operation.BuildIdentity || receipt.SessionID != operation.SessionID || receipt.CaptureID != operation.CaptureID || receipt.Generation != operation.Generation || operation.Process == nil || receipt.PID != operation.Process.PID {
			return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_RECEIPT_CHANGED")
		}
		switch receipt.Stage {
		case "checking_preferences", "preparing_executable_scope", "saving_preferences", "preferences_saved", "loading_preferences", "transparent_type_and_scope_readback", "connecting", "dispatching_registry_operation", "disconnecting", "disabling_preferences", "removing_preferences":
			if receipt.Terminal || receipt.Outcome != "pending" {
				return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_RECEIPT_INVALID")
			}
		case "completed":
			if !receipt.Terminal || receipt.Outcome != "completed" || receipt.Result == nil || receipt.Result.OperationID != operation.ID || receipt.Result.OperationAction != operation.Action || receipt.Result.OperationState != "completed" || receipt.Result.BuildIdentity != operation.BuildIdentity || receipt.Result.Registry.RegistryID != operation.Registry.RegistryID || receipt.Result.Registry.RegistryEpoch != operation.Registry.RegistryEpoch || operation.Registry.ProviderEpoch != "" && receipt.Result.Registry.ProviderEpoch != operation.Registry.ProviderEpoch {
				return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_RECEIPT_INVALID")
			}
		case "cancelled", "failed":
			if !receipt.Terminal || receipt.Outcome != receipt.Stage {
				return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_RECEIPT_INVALID")
			}
		default:
			return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_RECEIPT_INVALID")
		}
		observation.Receipt = &receipt
	} else if !errors.Is(err, os.ErrNotExist) {
		return observation, err
	}
	raw, err = os.ReadFile(operation.ReceiptPath + ".cancel")
	if err == nil {
		var cancel ConfigureOperation
		if err = json.Unmarshal(raw, &cancel); err != nil {
			return observation, err
		}
		a, _ := json.Marshal(cancel)
		b, _ := json.Marshal(operation)
		if string(a) != string(b) {
			return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_CANCEL_OWNER_CHANGED")
		}
		observation.CancelRequested = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return observation, err
	}
	// Wait's output synchronization and durable exit observation are part of
	// retirement. A transient ESRCH must not outrun the live exit observer.
	if observer != nil {
		select {
		case <-observer.done:
		default:
			return observation, nil
		}
	}
	raw, err = os.ReadFile(operation.ReceiptPath + ".exit")
	if err == nil {
		var exit configureExit
		if err = json.Unmarshal(raw, &exit); err != nil {
			return observation, err
		}
		a, _ := json.Marshal(exit.Operation)
		b, _ := json.Marshal(operation)
		if string(a) != string(b) {
			return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_EXIT_OWNER_CHANGED")
		}
		if exit.OutputError {
			return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_OUTPUT_UNCONFIRMED")
		}
		observation.Exited = true
		observation.ExitCode = &exit.ExitCode
		if receipt := observation.Receipt; exit.ExitCode != 0 && receipt != nil && receipt.Terminal && receipt.Stage == "failed" && receipt.Outcome == "failed" && receipt.LastStage == "checking_preferences" && receipt.ErrorDomain != "" {
			observation.BeforeEffectsFailure = &ConfigureBeforeEffectsError{Domain: receipt.ErrorDomain, Code: receipt.ErrorCode}
		}
		return observation, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return observation, err
	}
	if operation.Process == nil {
		return observation, errors.New("IOS_SIMULATOR_CAPTURE_OPERATION_PROCESS_UNCONFIRMED")
	}
	boot, err := providers.ReadHostRuntimeBoot()
	if err != nil {
		return observation, err
	}
	if boot != operation.HostBoot {
		observation.Exited = true
		return observation, nil
	}
	process, alive, err := providers.ReadRuntimeProcess(operation.Process.PID)
	if err != nil {
		return observation, err
	}
	observation.Exited = !alive || process != *operation.Process
	return observation, nil
}

// Cancellation does not kill a permission writer or assert absence. Its original
// callback consumes this exact owner request before any subsequent activation.
func (c Component) CancelConfigure(operation ConfigureOperation) error {
	return writeConfigureReceipt(operation.ReceiptPath+".cancel", operation)
}

// Run attachment/return may await the original completion, outside Netplane's
// global mutex. Status and cancellation continue to service that same writer.
// Restarted Engines query durable facts; they never create a replacement waiter
// by redispatching a command or polling an uncertain producer.
func (c Component) WaitConfigure(ctx context.Context, operation ConfigureOperation) error {
	configureObservers.Lock()
	observer := configureObservers.active[operation.ID]
	configureObservers.Unlock()
	if observer != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-observer.done:
			configureObservers.Lock()
			err := observer.err
			configureObservers.Unlock()
			return err
		}
	}
	observation, err := c.ReadConfigure(operation)
	if err != nil {
		return err
	}
	if !observation.Exited {
		return ErrConfigurePending
	}
	return nil
}
