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

static int google_ultra_call_host(cliproxy_host_api* api, const char* method, const uint8_t* request, size_t request_len, cliproxy_buffer* response) {
	return api->call(api->host_ctx, method, request, request_len, response);
}
static void google_ultra_free_host_buffer(cliproxy_host_api* api, void* ptr, size_t len) {
	api->free_buffer(ptr, len);
}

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
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

const (
	pluginID           = "google-ultra-cpa"
	providerName       = ultravault.CPAProviderName
	pluginDisplayName  = "Google Ultra"
	resourceBasePath   = "/v0/resource/plugins/" + pluginID
	managementBasePath = "/v0/management"
)

var pluginVersion = "dev"

var (
	hostAPI            atomic.Pointer[C.cliproxy_host_api]
	hostCallOverrideMu sync.RWMutex
	hostCallOverrideFn func(method string, request []byte) ([]byte, error)
	clockNow           = func() time.Time { return time.Now().UTC() }
	ctrl               = newPluginController()
	handleMethodFunc   = handleMethod
)

func setHostCallOverride(fn func(method string, request []byte) ([]byte, error)) {
	hostCallOverrideMu.Lock()
	hostCallOverrideFn = fn
	hostCallOverrideMu.Unlock()
}

func getHostCallOverride() func(method string, request []byte) ([]byte, error) {
	hostCallOverrideMu.RLock()
	fn := hostCallOverrideFn
	hostCallOverrideMu.RUnlock()
	return fn
}

type pluginStatusError struct {
	status            int
	message           string
	retryable         bool
	retryAfterSeconds int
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
	Code              string `json:"code"`
	Message           string `json:"message"`
	Retryable         bool   `json:"retryable,omitempty"`
	HTTPStatus        int    `json:"http_status,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

type registration struct {
	SchemaVersion uint32                   `json:"schema_version"`
	Metadata      pluginapi.Metadata       `json:"metadata"`
	Capabilities  registrationCapabilities `json:"capabilities"`
}

type registrationCapabilities struct {
	ModelProvider         bool                         `json:"model_provider"`
	AuthProvider          bool                         `json:"auth_provider"`
	Executor              bool                         `json:"executor"`
	ExecutorModelScope    pluginapi.ExecutorModelScope `json:"executor_model_scope,omitempty"`
	ExecutorInputFormats  []string                     `json:"executor_input_formats,omitempty"`
	ExecutorOutputFormats []string                     `json:"executor_output_formats,omitempty"`
	ManagementAPI         bool                         `json:"management_api"`
	QuotaProvider         bool                         `json:"quota_provider"`
}

type identifierResponse struct {
	Identifier string `json:"identifier"`
}

type managementRegistrationResponse struct {
	Routes    []pluginapi.ManagementRoute `json:"routes,omitempty"`
	Resources []pluginapi.ResourceRoute   `json:"resources,omitempty"`
}

type executorStreamRequest struct {
	pluginapi.ExecutorRequest
	StreamID       string `json:"stream_id,omitempty"`
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

type synchronousStreamResponse struct {
	Headers http.Header                     `json:"headers,omitempty"`
	Chunks  []pluginapi.ExecutorStreamChunk `json:"chunks,omitempty"`
}

type hostStreamMessage struct {
	StreamID    string         `json:"stream_id"`
	Payload     []byte         `json:"payload,omitempty"`
	Error       string         `json:"error,omitempty"`
	ErrorDetail *envelopeError `json:"error_detail,omitempty"`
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

func callHandler(method string, body []byte) (raw []byte, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("google-ultra-cpa: panic handling %s: %v\n%s", method, rec, debug.Stack())
			raw, err = nil, pluginStatusError{
				status:  http.StatusInternalServerError,
				message: fmt.Sprintf("google-ultra-cpa: internal error handling %s", method),
			}
		}
	}()
	return handleMethodFunc(method, body)
}

//export cliproxyPluginFree
func cliproxyPluginFree(ptr unsafe.Pointer, _ C.size_t) {
	if ptr != nil {
		C.free(ptr)
	}
}

//export cliproxyPluginShutdown
func cliproxyPluginShutdown() {
	ctrl.QuiesceAndStop()
	hostAPI.Store(nil)
}

func handleMethod(method string, request []byte) ([]byte, error) {
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		var req lifecycleRequest
		if len(request) > 0 && json.Unmarshal(request, &req) != nil {
			return nil, pluginStatusError{status: http.StatusBadRequest, message: "invalid lifecycle JSON payload"}
		}
		if err := ctrl.ApplyConfig(req.ConfigYAML); err != nil {
			return nil, pluginStatusError{status: http.StatusBadRequest, message: err.Error()}
		}
		return okEnvelope(buildPluginRegistration(ctrl.EndpointBridgeEnabled()))

	case pluginabi.MethodPluginQuiesce, pluginabi.MethodPluginShutdown:
		ctrl.QuiesceAndStop()
		return okEnvelope(struct{}{})

	case pluginabi.MethodModelStatic:
		return okEnvelope(pluginapi.ModelResponse{Provider: providerName})

	case pluginabi.MethodModelForAuth:
		return handleModelsForAuth(request)

	case pluginabi.MethodAuthIdentifier:
		return okEnvelope(identifierResponse{Identifier: providerName})

	case pluginabi.MethodAuthParse:
		return handleParseAuth(request)

	case pluginabi.MethodAuthLoginStart:
		return handleLoginStart(request)

	case pluginabi.MethodAuthLoginPoll:
		return handleLoginPoll(request)

	case pluginabi.MethodAuthRefresh:
		return handleRefreshAuth(request)

	case pluginabi.MethodExecutorIdentifier:
		return okEnvelope(identifierResponse{Identifier: providerName})

	case pluginabi.MethodExecutorExecute:
		return handleExecute(request)

	case pluginabi.MethodExecutorExecuteStream:
		return handleExecuteStream(request)

	case pluginabi.MethodExecutorCountTokens:
		return handleCountTokens(request)

	case pluginabi.MethodExecutorHTTPRequest:
		return handleHTTPRequest(request)

	case pluginabi.MethodManagementRegister:
		return okEnvelope(managementRegistrationResponse{
			Routes: []pluginapi.ManagementRoute{
				{Method: http.MethodGet, Path: statusRoutePath},
				{Method: http.MethodGet, Path: usageViewRoutePath},
				{Method: http.MethodPost, Path: actionRoutePath},
			},
			Resources: []pluginapi.ResourceRoute{
				{
					Path:        usageResourcePath,
					Menu:        "Google Ultra",
					Description: "Google AI Ultra multi-account control plane, monthly allowance quota, and Official Pi Runtime endpoint bridge.",
				},
				{
					Path:        loginResourcePath,
					Description: "Sign in to Google AI Ultra through the official Pi runtime.",
				},
			},
		})

	case pluginabi.MethodManagementHandle:
		return handleManagement(request)

	case methodQuotaIdentifier:
		return okEnvelope(identifierResponse{Identifier: providerName})

	case methodQuotaDescribe:
		return handleQuotaDescribe()

	case methodQuotaFetch:
		return handleQuotaFetch(request)

	case methodQuotaReset:
		return handleQuotaReset()

	default:
		return errorEnvelope("unknown_method", "unknown method: "+method), nil
	}
}

// buildPluginRegistration keeps the Interactions executor adapter registered across both Mode A and Mode B
// so UI and YAML A <-> B transitions never orphan CPA's executor router, while Mode A independently enforces
// 0 AuthParse records, 0 ModelForAuth models, and HTTP 403 on all executor.* entrypoints.
func buildPluginRegistration(_ bool) registration {
	caps := registrationCapabilities{
		ModelProvider:         true,
		AuthProvider:          true,
		ManagementAPI:         true,
		QuotaProvider:         true,
		Executor:              true,
		ExecutorModelScope:    pluginapi.ExecutorModelScopeOAuth,
		ExecutorInputFormats:  []string{"interactions"},
		ExecutorOutputFormats: []string{"interactions"},
	}
	return registration{
		SchemaVersion: pluginabi.SchemaVersion,
		Metadata: pluginapi.Metadata{
			Name:             pluginDisplayName,
			Version:          pluginVersion,
			Author:           "jessebldr",
			GitHubRepository: "https://github.com/jessebldr/google-ultra-cpa-plugin",
			Logo:             pluginLogoDataURI(),
			ConfigFields:     pluginConfigFields(),
		},
		Capabilities: caps,
	}
}

func handleManagement(raw []byte) ([]byte, error) {
	var req pluginapi.ManagementRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	switch req.Path {
	case managementBasePath + statusRoutePath:
		return handleStatusRoute()
	case managementBasePath + usageViewRoutePath:
		return handleUsageViewRoute(req)
	case managementBasePath + actionRoutePath:
		return handleActionRoute(req)
	case resourceBasePath + usageResourcePath:
		return handleUsageShell()
	case resourceBasePath + loginResourcePath:
		return handleLoginShell()
	default:
		return okEnvelope(pluginapi.ManagementResponse{
			StatusCode: http.StatusNotFound,
			Headers:    http.Header{"Content-Type": []string{"text/plain; charset=utf-8"}},
			Body:       []byte("Not found"),
		})
	}
}

func hostCall(method string, request []byte) ([]byte, error) {
	if fn := getHostCallOverride(); fn != nil {
		return fn(method, request)
	}
	api := hostAPI.Load()
	if api == nil || api.call == nil {
		return nil, errors.New("host API unavailable")
	}
	cMethod := C.CString(method)
	defer C.free(unsafe.Pointer(cMethod))
	var cReq unsafe.Pointer
	if len(request) > 0 {
		cReq = C.CBytes(request)
		defer C.free(cReq)
	}
	var resp C.cliproxy_buffer
	rc := C.google_ultra_call_host(api, cMethod, (*C.uint8_t)(cReq), C.size_t(len(request)), &resp)
	var out []byte
	if resp.ptr != nil && resp.len > 0 {
		out = C.GoBytes(resp.ptr, C.int(resp.len))
	}
	if resp.ptr != nil && api.free_buffer != nil {
		C.google_ultra_free_host_buffer(api, resp.ptr, resp.len)
	}
	if rc != 0 {
		return out, fmt.Errorf("host call %s returned %d", method, int(rc))
	}
	return out, nil
}

func callHostJSON(method string, req []byte, dst any) error {
	raw, err := hostCall(method, req)
	if err != nil {
		return err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("decode host callback %s: %w", method, err)
	}
	if !env.OK {
		if env.Error != nil && env.Error.Message != "" {
			return errors.New(env.Error.Message)
		}
		return fmt.Errorf("host callback %s failed", method)
	}
	if dst != nil && len(env.Result) > 0 {
		return json.Unmarshal(env.Result, dst)
	}
	return nil
}

func streamEmit(streamID string, payload []byte) error {
	body, _ := json.Marshal(hostStreamMessage{StreamID: streamID, Payload: payload})
	raw, err := hostCall(pluginabi.MethodHostStreamEmit, body)
	if err != nil {
		return err
	}
	var env envelope
	if err := json.Unmarshal(raw, &env); err == nil && !env.OK {
		if env.Error != nil && env.Error.Message != "" {
			return errors.New(env.Error.Message)
		}
		return errors.New("host rejected stream emit")
	}
	return nil
}

func streamClose(streamID string, err error) {
	msg := hostStreamMessage{StreamID: streamID}
	if err != nil {
		msg.Error = err.Error()
		msg.ErrorDetail = toEnvelopeError(err)
	}
	body, _ := json.Marshal(msg)
	_, _ = hostCall(pluginabi.MethodHostStreamClose, body)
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

func toEnvelopeError(err error) *envelopeError {
	if err == nil {
		return nil
	}
	var stErr pluginStatusError
	if errors.As(err, &stErr) {
		code := "execution_failed"
		switch stErr.status {
		case http.StatusBadRequest:
			code = "invalid_request"
		case http.StatusUnauthorized, http.StatusForbidden:
			code = "forbidden"
		case http.StatusTooManyRequests:
			code = "rate_limited"
		}
		return &envelopeError{
			Code:              code,
			Message:           stErr.message,
			Retryable:         stErr.retryable,
			HTTPStatus:        stErr.status,
			RetryAfterSeconds: stErr.retryAfterSeconds,
		}
	}
	return &envelopeError{
		Code:       "internal_error",
		Message:    strings.TrimSpace(err.Error()),
		HTTPStatus: http.StatusInternalServerError,
	}
}

func errorEnvelopeFromError(err error) []byte {
	raw, _ := json.Marshal(envelope{OK: false, Error: toEnvelopeError(err)})
	return raw
}

func writeResponse(out *C.cliproxy_buffer, payload []byte) {
	if out == nil || len(payload) == 0 {
		return
	}
	out.ptr = C.CBytes(payload)
	out.len = C.size_t(len(payload))
}
