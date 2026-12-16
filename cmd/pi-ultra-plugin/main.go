package main

/*
#include <stdint.h>
#include <stdlib.h>

typedef struct { void* ptr; size_t len; } cliproxy_buffer;
typedef int (*cliproxy_host_call_fn)(void*, const char*, const uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_host_free_fn)(void*, size_t);
typedef struct {
	uint32_t abi_version;
	void* host_ctx;
	cliproxy_host_call_fn call;
	cliproxy_host_free_fn free_buffer;
} cliproxy_host_api;
typedef int (*cliproxy_plugin_call_fn)(char*, uint8_t*, size_t, cliproxy_buffer*);
typedef void (*cliproxy_plugin_free_fn)(void*, size_t);
typedef void (*cliproxy_plugin_shutdown_fn)(void);
typedef struct {
	uint32_t abi_version;
	cliproxy_plugin_call_fn call;
	cliproxy_plugin_free_fn free_buffer;
	cliproxy_plugin_shutdown_fn shutdown;
} cliproxy_plugin_api;

extern int cliproxyPluginCall(char*, uint8_t*, size_t, cliproxy_buffer*);
extern void cliproxyPluginFree(void*, size_t);
extern void cliproxyPluginShutdown(void);
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

const (
	pluginID           = "pi-ultra-cpa"
	pluginRouteGroup   = "/plugins/pi-ultra"
	pluginDisplayName  = "Pi Ultra"
	resourceBasePath   = "/v0/resource/plugins/" + pluginID
	usageResourcePath  = "/usage"
	managementV0Prefix = "/v0/management"
	managementV8Prefix = "/v8/management"
)

var pluginVersion = "dev"

var (
	hostAPI      atomic.Pointer[C.cliproxy_host_api]
	pluginPlane  = newControlPlane(pistore.ResolveConfig(pistore.Options{}))
	dispatchFunc = handleMethod
)

type pluginStatusError struct {
	status  int
	message string
}

func (e pluginStatusError) Error() string   { return e.message }
func (e pluginStatusError) StatusCode() int { return e.status }

type lifecycleRequest struct {
	ConfigYAML []byte `json:"config_yaml"`
}

type envelope struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *envelopeError  `json:"error,omitempty"`
}

type envelopeError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Retryable  bool   `json:"retryable,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
}

type registration struct {
	SchemaVersion uint32                   `json:"schema_version"`
	Metadata      pluginapi.Metadata       `json:"metadata"`
	Capabilities  registrationCapabilities `json:"capabilities"`
}

type registrationCapabilities struct {
	ModelProvider bool `json:"model_provider"`
	AuthProvider  bool `json:"auth_provider"`
	Executor      bool `json:"executor"`
	ManagementAPI bool `json:"management_api"`
	QuotaProvider bool `json:"quota_provider"`
}

type managementRegistrationResponse struct {
	Routes    []pluginapi.ManagementRoute `json:"routes,omitempty"`
	Resources []pluginapi.ResourceRoute   `json:"resources,omitempty"`
}

func main() {}

//export cliproxy_plugin_init
func cliproxy_plugin_init(host *C.cliproxy_host_api, plugin *C.cliproxy_plugin_api) C.int {
	if plugin == nil {
		return 1
	}
	hostAPI.Store(host)
	plugin.abi_version = C.uint32_t(pluginabi.ABIVersion)
	plugin.call = C.cliproxy_plugin_call_fn(C.cliproxyPluginCall)
	plugin.free_buffer = C.cliproxy_plugin_free_fn(C.cliproxyPluginFree)
	plugin.shutdown = C.cliproxy_plugin_shutdown_fn(C.cliproxyPluginShutdown)
	return 0
}

//export cliproxyPluginCall
func cliproxyPluginCall(method *C.char, request *C.uint8_t, requestLen C.size_t, response *C.cliproxy_buffer) C.int {
	if response != nil {
		response.ptr = nil
		response.len = 0
	}
	if method == nil {
		writeResponse(response, errorEnvelope("invalid_method", "method is required"))
		return 1
	}
	var body []byte
	if request != nil && requestLen > 0 {
		body = C.GoBytes(unsafe.Pointer(request), C.int(requestLen))
	}
	raw, err := callHandler(C.GoString(method), body)
	if err != nil {
		writeResponse(response, errorEnvelopeFromError(err))
		return 1
	}
	writeResponse(response, raw)
	return 0
}

//export cliproxyPluginFree
func cliproxyPluginFree(ptr unsafe.Pointer, _ C.size_t) {
	if ptr != nil {
		C.free(ptr)
	}
}

//export cliproxyPluginShutdown
func cliproxyPluginShutdown() {
	pluginPlane.shutdown()
	hostAPI.Store(nil)
}

func callHandler(method string, body []byte) (raw []byte, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			log.Printf("pi-ultra-cpa: panic handling %s: %v\n%s", method, recovered, debug.Stack())
			raw = nil
			err = pluginStatusError{
				status:  http.StatusInternalServerError,
				message: fmt.Sprintf("pi-ultra-cpa: internal error handling %s", method),
			}
		}
	}()
	return dispatchFunc(method, body)
}

func pluginRegistration() registration {
	// Zero inference proxying invariant: ModelProvider, AuthProvider, Executor, and QuotaProvider
	// are strictly false. Model inference stays 100% inside Pi itself.
	return registration{
		SchemaVersion: pluginabi.SchemaVersion,
		Metadata: pluginapi.Metadata{
			Name:             pluginDisplayName,
			Version:          pluginVersion,
			Author:           "jessebldr",
			GitHubRepository: "https://github.com/jessebldr/pi-ultra-cpa-plugin",
			Logo:             pluginLogoDataURI(),
			ConfigFields:     pluginConfigFields(),
		},
		Capabilities: registrationCapabilities{
			ModelProvider: false,
			AuthProvider:  false,
			Executor:      false,
			ManagementAPI: true,
			QuotaProvider: false,
		},
	}
}

func handleMethod(method string, request []byte) ([]byte, error) {
	switch method {
	case pluginabi.MethodPluginRegister:
		configureLifecycle(request)
		pluginPlane.startBackgroundRotation(30 * time.Second)
		return okEnvelope(pluginRegistration())
	case pluginabi.MethodPluginReconfigure:
		configureLifecycle(request)
		return okEnvelope(pluginRegistration())
	case pluginabi.MethodPluginQuiesce, pluginabi.MethodPluginShutdown:
		pluginPlane.shutdown()
		return okEnvelope(struct{}{})
	case pluginabi.MethodModelStatic, pluginabi.MethodModelForAuth:
		return okEnvelope(pluginapi.ModelResponse{Provider: pistore.ProviderID})
	case pluginabi.MethodExecutorExecute, pluginabi.MethodExecutorExecuteStream, pluginabi.MethodExecutorCountTokens, pluginabi.MethodExecutorHTTPRequest:
		return nil, pluginStatusError{
			status:  http.StatusForbidden,
			message: "pi-ultra-cpa never proxies model inference; run google-ai-ultra models directly inside Pi",
		}
	case pluginabi.MethodManagementRegister:
		return okEnvelope(managementRegistrationResponse{
			Routes: []pluginapi.ManagementRoute{
				{Method: http.MethodGet, Path: pluginRouteGroup + "/status"},
				{Method: http.MethodGet, Path: pluginRouteGroup + "/usage/view"},
				{Method: http.MethodPost, Path: pluginRouteGroup + "/accounts/activate"},
				{Method: http.MethodPost, Path: pluginRouteGroup + "/accounts/update"},
				{Method: http.MethodPost, Path: pluginRouteGroup + "/accounts/delete"},
				{Method: http.MethodPost, Path: pluginRouteGroup + "/settings"},
				{Method: http.MethodPost, Path: pluginRouteGroup + "/login/start"},
				{Method: http.MethodGet, Path: pluginRouteGroup + "/login/status"},
				{Method: http.MethodPost, Path: pluginRouteGroup + "/login/callback"},
				{Method: http.MethodDelete, Path: pluginRouteGroup + "/login/session"},
			},
			Resources: []pluginapi.ResourceRoute{
				{
					Path:        usageResourcePath,
					Menu:        pluginDisplayName,
					Description: "Manages Pi Google AI Ultra accounts, upstream allowance quota, and local session usage.",
				},
			},
		})
	case pluginabi.MethodManagementHandle:
		return handleManagement(request)
	default:
		return errorEnvelope("unknown_method", "unknown method: "+method), nil
	}
}

func configureLifecycle(raw []byte) {
	var req lifecycleRequest
	if json.Unmarshal(raw, &req) == nil && len(req.ConfigYAML) > 0 {
		pluginPlane.configure(req.ConfigYAML)
	}
}

func normalizeManagementPath(rawPath string) string {
	path := strings.TrimSpace(rawPath)
	switch {
	case strings.HasPrefix(path, managementV8Prefix+"/"):
		return strings.TrimPrefix(path, managementV8Prefix)
	case strings.HasPrefix(path, managementV0Prefix+"/"):
		return strings.TrimPrefix(path, managementV0Prefix)
	default:
		return path
	}
}

func handleManagement(raw []byte) ([]byte, error) {
	var req pluginapi.ManagementRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if req.Path == resourceBasePath+usageResourcePath || req.Path == usageResourcePath {
		return handleUsageShell()
	}

	switch normalizeManagementPath(req.Path) {
	case pluginRouteGroup + "/status":
		return pluginPlane.handleStatusJSON(req)
	case pluginRouteGroup + "/usage/view":
		return pluginPlane.handleUsageView(req)
	case pluginRouteGroup + "/accounts/activate":
		return pluginPlane.handleActivateAccount(req)
	case pluginRouteGroup + "/accounts/update":
		return pluginPlane.handleUpdateAccount(req)
	case pluginRouteGroup + "/accounts/delete":
		return pluginPlane.handleDeleteAccount(req)
	case pluginRouteGroup + "/settings":
		return pluginPlane.handleUpdateSettings(req)
	case pluginRouteGroup + "/login/start":
		return pluginPlane.handleLoginStartAPI(req)
	case pluginRouteGroup + "/login/status":
		return pluginPlane.handleLoginStatusAPI(req)
	case pluginRouteGroup + "/login/callback":
		return pluginPlane.handleLoginCallbackAPI(req)
	case pluginRouteGroup + "/login/session":
		return pluginPlane.handleLoginCancelAPI(req)
	default:
		return okEnvelope(pluginapi.ManagementResponse{
			StatusCode: http.StatusNotFound,
			Headers:    http.Header{"Content-Type": []string{"text/plain; charset=utf-8"}},
			Body:       []byte("Not found"),
		})
	}
}

func okEnvelope(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(envelope{OK: true, Result: raw})
}

func errorEnvelope(code, message string) []byte {
	raw, _ := json.Marshal(envelope{OK: false, Error: &envelopeError{Code: code, Message: message}})
	return raw
}

func errorEnvelopeFromError(err error) []byte {
	if err == nil {
		return errorEnvelope("plugin_error", "plugin call failed")
	}
	status := 0
	var statusErr interface{ StatusCode() int }
	if errors.As(err, &statusErr) {
		status = statusErr.StatusCode()
	}
	raw, _ := json.Marshal(envelope{
		OK: false,
		Error: &envelopeError{
			Code:       "plugin_error",
			Message:    err.Error(),
			Retryable:  status == http.StatusTooManyRequests || status >= http.StatusInternalServerError,
			HTTPStatus: status,
		},
	})
	return raw
}

func writeResponse(response *C.cliproxy_buffer, raw []byte) {
	if response == nil || len(raw) == 0 {
		return
	}
	ptr := C.CBytes(raw)
	if ptr == nil {
		return
	}
	response.ptr = ptr
	response.len = C.size_t(len(raw))
}
