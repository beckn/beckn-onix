package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beckn-one/beckn-onix/core/module"
	"github.com/beckn-one/beckn-onix/core/module/handler"
	"github.com/beckn-one/beckn-onix/pkg/model"
	"github.com/beckn-one/beckn-onix/pkg/plugin"
	"github.com/beckn-one/beckn-onix/pkg/plugin/definition"
	"github.com/stretchr/testify/mock"
)

// MockPluginManager implements handler.PluginManager for testing.
type MockPluginManager struct {
	mock.Mock
	policyCheckerFunc func(ctx context.Context, manifestLoader definition.ManifestLoader, cfg *plugin.Config) (definition.PolicyChecker, error)
}

type stubPolicyChecker struct {
	err error
}

func (s stubPolicyChecker) CheckPolicy(*model.StepContext) error {
	return s.err
}

// Middleware returns a middleware function based on the provided configuration.
func (m *MockPluginManager) Middleware(ctx context.Context, cfg *plugin.Config) (func(http.Handler) http.Handler, error) {
	return nil, nil
}

// SignValidator returns a mock implementation of the Verifier interface.
func (m *MockPluginManager) SignValidator(ctx context.Context, cfg *plugin.Config) (definition.SignValidator, error) {
	return nil, nil
}

// Validator returns a mock implementation of the SchemaValidator interface.
func (m *MockPluginManager) Validator(ctx context.Context, cfg *plugin.Config) (definition.SchemaValidator, error) {
	return nil, nil
}

// Router returns a mock implementation of the Router interface.
func (m *MockPluginManager) Router(ctx context.Context, cfg *plugin.Config) (definition.Router, error) {
	return nil, nil
}

// Publisher returns a mock implementation of the Publisher interface.
func (m *MockPluginManager) Publisher(ctx context.Context, cfg *plugin.Config) (definition.Publisher, error) {
	return nil, nil
}

// Signer returns a mock implementation of the Signer interface.
func (m *MockPluginManager) Signer(ctx context.Context, cfg *plugin.Config) (definition.Signer, error) {
	return nil, nil
}

// Step returns a mock implementation of the Step interface.
func (m *MockPluginManager) Step(ctx context.Context, cfg *plugin.Config) (definition.Step, error) {
	return nil, nil
}

// Translator returns a mock implementation of the Translator interface.
func (m *MockPluginManager) Translator(ctx context.Context, cfg *plugin.Config) (definition.Translator, error) {
	return nil, nil
}

// PayloadTransformer returns a mock implementation of the Step interface.
func (m *MockPluginManager) PayloadTransformer(ctx context.Context, translator definition.Translator, cfg *plugin.Config) (definition.Step, error) {
	return nil, nil
}

// Cache returns a mock implementation of the Cache interface.
func (m *MockPluginManager) Cache(ctx context.Context, cfg *plugin.Config) (definition.Cache, error) {
	return nil, nil
}

// Registry returns a mock implementation of the RegistryLookup interface.
func (m *MockPluginManager) Registry(ctx context.Context, cache definition.Cache, cfg *plugin.Config) (definition.RegistryLookup, error) {
	return nil, nil
}

// KeyManager returns a mock implementation of the KeyManager interface.
func (m *MockPluginManager) KeyManager(ctx context.Context, rLookup definition.RegistryLookup, cfg *plugin.Config) (definition.KeyManager, error) {
	return nil, nil
}

func (m *MockPluginManager) ManifestLoader(ctx context.Context, cache definition.Cache, lookup definition.RegistryMetadataLookup, cfg *plugin.Config) (definition.ManifestLoader, error) {
	return nil, nil
}

// TransportWrapper returns a mock implementation of the TransportWrapper interface.
func (m *MockPluginManager) TransportWrapper(ctx context.Context, cfg *plugin.Config) (definition.TransportWrapper, error) {
	return nil, nil
}

// SchemaValidator returns a mock implementation of the SchemaValidator interface.
func (m *MockPluginManager) SchemaValidator(ctx context.Context, cfg *plugin.Config) (definition.SchemaValidator, error) {
	return nil, nil
}

func (m *MockPluginManager) PayloadStore(_ context.Context, _ definition.Cache, _ string, _ *plugin.Config) (definition.PayloadStore, error) {
	return nil, nil
}

func (m *MockPluginManager) CatalogPublisher(_ context.Context, _ definition.KeyManager, _ definition.CatalogBlobStore, _ definition.RegistryLookup, _ *plugin.Config) (definition.CatalogPublisher, error) {
	return nil, nil
}

func (m *MockPluginManager) CatalogBlobStore(_ context.Context, _ *plugin.Config) (definition.CatalogBlobStore, error) {
	return nil, nil
}

// PolicyChecker returns a mock implementation of the PolicyChecker interface.
func (m *MockPluginManager) PolicyChecker(ctx context.Context, manifestLoader definition.ManifestLoader, cfg *plugin.Config) (definition.PolicyChecker, error) {
	if m.policyCheckerFunc != nil {
		return m.policyCheckerFunc(ctx, manifestLoader, cfg)
	}
	return nil, nil
}

func (m *MockPluginManager) SchemaVersionMediator(_ context.Context, _ definition.ManifestLoader, _ definition.Translator, _ *plugin.Config) (definition.SchemaVersionMediator, error) {
	return nil, nil
}

// mockRun is a mock implementation of the `run` function, simulating a successful run.
func mockRun(ctx context.Context, configPath string) error {
	return nil // Simulate a successful run
}

// TestMainFunction tests the main function execution, including command-line argument parsing.
func TestMainFunction(t *testing.T) {
	// Backup original run function and restore it after test
	origRun := runFunc
	defer func() { runFunc = origRun }()
	runFunc = mockRun

	origArgs := os.Args
	defer func() { os.Args = origArgs }()

	// Set mock command-line arguments
	os.Args = []string{"cmd", "-config=../../config/test-config.yaml"}

	fs := flag.NewFlagSet("test", flag.ExitOnError)
	fs.StringVar(&configPath, "config", "../../config/clientSideHandler-config.yaml", "Path to the configuration file")

	if err := fs.Parse(os.Args[1:]); err != nil {
		t.Fatalf("Failed to parse flags: %v", err)
	}
	main()
}

func TestRunSuccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	configPath := "../test/validConfig.yaml"

	// Mock dependencies
	originalNewManager := newManagerFunc
	newManagerFunc = func(ctx context.Context, cfg *plugin.ManagerConfig) (*plugin.Manager, func(), error) {
		return &plugin.Manager{}, func() {}, nil
	}
	defer func() { newManagerFunc = originalNewManager }()

	originalNewServer := newServerFunc
	newServerFunc = func(ctx context.Context, mgr handler.PluginManager, cfg *Config) (http.Handler, error) {
		return http.NewServeMux(), nil
	}
	defer func() { newServerFunc = originalNewServer }()

	if err := run(ctx, filepath.Clean(configPath)); err != nil {
		t.Errorf("Expected no error, but got: %v", err)
	}
}

// TestRunFailure validates failure scenarios for the run function.
func TestRunFailure(t *testing.T) {
	tests := []struct {
		name        string
		configData  string
		mockMgr     func() (*MockPluginManager, func(), error)
		mockLogger  func(cfg *Config) error
		mockServer  func(ctx context.Context, mgr handler.PluginManager, cfg *Config) (http.Handler, error)
		expectedErr string
	}{
		{
			name:       "Invalid Config File",
			configData: "invalid_config.yaml",
			mockMgr: func() (*MockPluginManager, func(), error) {
				return &MockPluginManager{}, func() {}, nil
			},
			mockLogger: func(cfg *Config) error {
				return nil
			},
			mockServer: func(ctx context.Context, mgr handler.PluginManager, cfg *Config) (http.Handler, error) {
				return nil, errors.New("failed to start server")
			},
			expectedErr: "failed to initialize config: invalid config: missing app name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			testFilePath := tt.configData
			mockConfig := `invalid: "config"`
			err := os.WriteFile(testFilePath, []byte(mockConfig), 0644)
			if err != nil {
				t.Errorf("Failed to create test config file: %v", err)
			}
			defer os.Remove(testFilePath)

			// Mock dependencies
			originalNewManager := newManagerFunc
			// Ensure newManagerFunc is never nil to avoid panic if invoked.
			newManagerFunc = func(ctx context.Context, cfg *plugin.ManagerConfig) (*plugin.Manager, func(), error) {
				_, closer, err := tt.mockMgr()
				if err != nil {
					return nil, closer, err
				}
				// Return a deterministic error so the code path exits cleanly if reached.
				return nil, closer, errors.New("mock manager error")
			}
			defer func() { newManagerFunc = originalNewManager }()

			originalNewServer := newServerFunc
			newServerFunc = func(ctx context.Context, mgr handler.PluginManager, cfg *Config) (http.Handler, error) {
				return tt.mockServer(ctx, mgr, cfg)
			}
			defer func() { newServerFunc = originalNewServer }()

			// Run function
			err = run(ctx, testFilePath)
			if err == nil {
				t.Errorf("Expected error, but got nil")
			} else if err.Error() != tt.expectedErr {
				t.Errorf("Expected error '%s', but got '%s'", tt.expectedErr, err.Error())
			}
		})
	}
}

// writeTestConfig writes a minimal adapter config with the given port.
func writeTestConfig(t *testing.T, port string) string {
	t.Helper()
	cfg := fmt.Sprintf(`appName: "testAdapter"
log:
  level: debug
  destinations:
    - type: stdout
http:
  port: "%s"
`, port)
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(cfg), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}
	return path
}

// TestRunShutdownRunsClosers verifies that cancelling the context drains the
// HTTP server and runs the plugin closers.
func TestRunShutdownRunsClosers(t *testing.T) {
	closerRan := false
	origNewManager := newManagerFunc
	newManagerFunc = func(ctx context.Context, cfg *plugin.ManagerConfig) (*plugin.Manager, func(), error) {
		return &plugin.Manager{}, func() { closerRan = true }, nil
	}
	defer func() { newManagerFunc = origNewManager }()

	origNewServer := newServerFunc
	newServerFunc = func(ctx context.Context, mgr handler.PluginManager, cfg *Config) (http.Handler, error) {
		return http.NewServeMux(), nil
	}
	defer func() { newServerFunc = origNewServer }()

	configPath := writeTestConfig(t, "0") // port 0: ephemeral listener

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- run(ctx, configPath) }()

	// Let the server bind first: Shutdown before ListenAndServe would not
	// stop a server that has not started yet.
	time.Sleep(200 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected clean shutdown, got: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not return after cancellation")
	}
	if !closerRan {
		t.Fatal("expected plugin closers to run on shutdown")
	}
}

// TestRunListenFailureReturnsError verifies that a failed ListenAndServe
// fails run() and still runs the closers, instead of leaving the process
// serving nothing.
func TestRunListenFailureReturnsError(t *testing.T) {
	closerRan := false
	origNewManager := newManagerFunc
	newManagerFunc = func(ctx context.Context, cfg *plugin.ManagerConfig) (*plugin.Manager, func(), error) {
		return &plugin.Manager{}, func() { closerRan = true }, nil
	}
	defer func() { newManagerFunc = origNewManager }()

	origNewServer := newServerFunc
	newServerFunc = func(ctx context.Context, mgr handler.PluginManager, cfg *Config) (http.Handler, error) {
		return http.NewServeMux(), nil
	}
	defer func() { newServerFunc = origNewServer }()

	configPath := writeTestConfig(t, "99999") // invalid port: fails immediately

	err := run(context.Background(), configPath)
	if err == nil || !strings.Contains(err.Error(), "ListenAndServe") {
		t.Fatalf("expected a ListenAndServe error, got: %v", err)
	}
	if !closerRan {
		t.Fatal("expected plugin closers to run on the failure path")
	}
}

// TestInitConfigSuccess tests the successful initialization of the config.
func TestInitConfigSuccess(t *testing.T) {
	tests := []struct {
		name       string
		configData string
	}{
		{
			name: "Valid Config",
			configData: `
appName: "TestApp"
http:
  port: "8080"
  timeout:
    read: 5
    write: 5
    idle: 10
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := "test_config_success.yaml"
			defer os.Remove(configPath)

			err := os.WriteFile(configPath, []byte(tt.configData), 0644)
			if err != nil {
				t.Errorf("Failed to create test config file: %v", err)
			}

			_, err = initConfig(context.Background(), configPath)
			if err != nil {
				t.Errorf("Expected no error, but got: %v", err)
			}
		})
	}
}

// TestInitConfigFailure tests failure scenarios for config initialization.
func TestInitConfigFailure(t *testing.T) {
	tests := []struct {
		name        string
		configData  string
		expectedErr string
	}{
		{
			name:        "Invalid YAML Format",
			configData:  `appName: "TestApp"\nhttp: { invalid_yaml }`,
			expectedErr: "could not decode config",
		},
		{
			name:        "Missing Required Fields",
			configData:  `appName: ""\nhttp:\n  timeout:\n    read: 5\n`,
			expectedErr: "could not decode config: yaml: did not find expected key",
		},
		{
			name:        "Non-Existent File",
			configData:  "",
			expectedErr: "could not open config file",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := "test_config_failure.yaml"

			if tt.configData != "" {
				err := os.WriteFile(configPath, []byte(tt.configData), 0644)
				if err != nil {
					t.Errorf("Failed to create test config file: %v", err)
				}
				defer os.Remove(configPath)
			} else {
				// Ensure file does not exist for non-existent file test
				os.Remove(configPath)
			}

			_, err := initConfig(context.Background(), configPath)
			if err == nil {
				t.Errorf("Expected error but got nil")
			} else if !strings.Contains(err.Error(), tt.expectedErr) {
				t.Errorf("Expected error containing '%s', but got '%s'", tt.expectedErr, err.Error())
			}
		})
	}
}

// TestNewServerSuccess tests successful server creation.
func TestNewServerSuccess(t *testing.T) {
	tests := []struct {
		name    string
		modules []module.Config
	}{
		{
			name:    "Successful server creation with no modules",
			modules: []module.Config{}, // No modules to simplify the test
		},
	}

	mockMgr := new(MockPluginManager) // Mocking PluginManager

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Config{
				Modules: tt.modules,
				HTTP: httpConfig{
					Port: "8080",
					Timeouts: timeoutConfig{
						Read:  5,
						Write: 5,
						Idle:  10,
					},
				},
			}

			handler, err := newServer(context.Background(), mockMgr, cfg)

			if err != nil {
				t.Errorf("Expected no error, but got: %v", err)
			}
			if handler == nil {
				t.Errorf("Expected handler to be non-nil, but got nil")
			}
		})
	}
}

func TestNewServerRejectsPolicyViolation(t *testing.T) {
	mockMgr := &MockPluginManager{
		policyCheckerFunc: func(ctx context.Context, manifestLoader definition.ManifestLoader, cfg *plugin.Config) (definition.PolicyChecker, error) {
			return stubPolicyChecker{err: model.NewBadReqErr("", errors.New("blocked by policy"))}, nil
		},
	}

	cfg := &Config{
		Modules: []module.Config{
			{
				Name: "policy-module",
				Path: "/policy",
				Handler: handler.Config{
					Type: handler.HandlerTypeStd,
					Plugins: handler.PluginCfg{
						PolicyChecker: &plugin.Config{ID: "mock-policy"},
					},
					Steps: []string{"checkPolicy"},
				},
			},
		},
	}

	h, err := newServer(context.Background(), mockMgr, cfg)
	if err != nil {
		t.Fatalf("expected no error creating server, got %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/policy", strings.NewReader(`{"context":{"action":"confirm"}}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for policy violation, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "NACK") {
		t.Fatalf("expected NACK response, got %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "blocked by policy") {
		t.Fatalf("expected policy error in response, got %s", rec.Body.String())
	}
}

// TestNewServerFailure tests failure scenarios when creating a server.
func TestNewServerFailure(t *testing.T) {
	tests := []struct {
		name    string
		modules []module.Config
	}{
		{
			name: "Module registration failure",
			modules: []module.Config{
				{
					Name: "InvalidModule",
					Path: "/invalid",
				},
			},
		},
	}

	mockMgr := new(MockPluginManager) // Mocking PluginManager

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &Config{
				Modules: tt.modules,
				HTTP: httpConfig{
					Port: "8080",
					Timeouts: timeoutConfig{
						Read:  5,
						Write: 5,
						Idle:  10,
					},
				},
			}

			handler, err := newServer(context.Background(), mockMgr, cfg)

			if err == nil {
				t.Errorf("Expected an error, but got nil")
			}
			if handler != nil {
				t.Errorf("Expected handler to be nil, but got a non-nil value")
			}
		})
	}
}

// TestValidateConfigSuccess tests validation of a correct config.
func TestValidateConfigSuccess(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{
			name: "Valid Config",
			cfg: Config{
				AppName: "TestApp",
				HTTP: httpConfig{
					Port: "8080",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateConfig(&tt.cfg)
			if err != nil {
				t.Errorf("Expected no error, but got: %v", err)
			}
		})
	}
}

// TestValidateConfigFailure tests validation failures for incorrect config.
func TestValidateConfigFailure(t *testing.T) {
	tests := []struct {
		name        string
		cfg         Config
		expectedErr string
	}{
		{
			name: "Missing AppName",
			cfg: Config{
				AppName: "",
				HTTP: httpConfig{
					Port: "8080",
				},
			},
			expectedErr: "missing app name",
		},
		{
			name: "Missing Port",
			cfg: Config{
				AppName: "TestApp",
				HTTP: httpConfig{
					Port: "",
				},
			},
			expectedErr: "missing port",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateConfig(&tt.cfg)
			if err == nil {
				t.Errorf("Expected error '%s', but got nil", tt.expectedErr)
			} else if err.Error() != tt.expectedErr {
				t.Errorf("Expected error '%s', but got '%s'", tt.expectedErr, err.Error())
			}
		})
	}
}
