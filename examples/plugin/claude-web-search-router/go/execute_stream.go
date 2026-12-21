package main

import (
	"context"
	"fmt"
	"github.com/router-for-me/CLIProxyAPI/v8/examples/plugin/internal/bridge"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	wire "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2/pb"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	"net/http"
	"strings"
)

type streamOrchestrationRunner func(context.Context, pluginapi.ExecutorRequest, string, string) error
type pluginStreamCloser func(string, string)
type hostKey struct{}

func withHost(host bridge.Host) context.Context {
	return context.WithValue(context.Background(), hostKey{}, host)
}
func hostFromContext(ctx context.Context) bridge.Host {
	if host, ok := ctx.Value(hostKey{}).(bridge.Host); ok {
		return host
	}
	return bridge.Host{Legacy: callHost}
}

// runWebSearchStreamDispatch selects the streaming orchestration by inbound
// protocol: OpenAI Responses turns run the client's own model with function-tool
// web_search orchestration, while Claude turns keep the existing backend fallback.
func runWebSearchStreamDispatch(ctx context.Context, exec pluginapi.ExecutorRequest, hostCallbackID, pluginStreamID string) error {
	if isOpenAIResponsesSourceFormat(exec.SourceFormat) {
		return runOpenAIResponsesOrchestrationStream(ctx, exec, hostCallbackID, pluginStreamID)
	}
	return runWebSearchStreamOrchestration(ctx, exec, hostCallbackID, pluginStreamID)
}

// Copy only the fields the detached worker reads. It never retains the invocation or credential storage.
func ownStreamInput(call *wire.Call) (rpcExecutorRequest, error) {
	var input struct {
		OriginalRequest, Payload []byte
		Model                    string
		SourceFormat             string
		Metadata                 map[string]any
		StreamID                 string `json:"stream_id"`
		HostCallbackID           string `json:"host_callback_id"`
	}
	if err := call.Decode(&input); err != nil {
		return rpcExecutorRequest{}, err
	}
	return rpcExecutorRequest{ExecutorRequest: pluginapi.ExecutorRequest{Model: input.Model, SourceFormat: input.SourceFormat, OriginalRequest: input.OriginalRequest, Payload: input.Payload, Metadata: input.Metadata}, StreamID: input.StreamID, HostCallbackID: input.HostCallbackID}, nil
}
func executeStream(raw bridge.Request) (any, error) {
	var req rpcExecutorRequest
	var err error
	if raw.Call == nil {
		err = raw.Decode(&req)
	} else {
		req, err = ownStreamInput(raw.Call)
	}
	if err != nil {
		return nil, err
	}
	ctx := withHost(raw.Host(callHost))
	out, err := launchStream(ctx, req, runWebSearchStreamDispatch, func(id, message string) { closePluginStream(ctx, id, message) })
	if err != nil {
		return nil, err
	}
	if raw.Call != nil {
		return &wire.Result{Data: out, Mode: pb.StreamMode_ASYNC}, nil
	}
	return out, nil
}
func startExecutorStream(req rpcExecutorRequest, runner streamOrchestrationRunner, closeStream pluginStreamCloser) ([]byte, error) {
	out, err := launchStream(context.Background(), req, runner, closeStream)
	if err != nil {
		return errorEnvelope("executor_error", err.Error()), nil
	}
	return okEnvelope(out)
}
func launchStream(ctx context.Context, req rpcExecutorRequest, runner streamOrchestrationRunner, closeStream pluginStreamCloser) (any, error) {
	streamID := strings.TrimSpace(req.StreamID)
	if streamID == "" || runner == nil {
		return nil, pluginabi.NewError("executor_error", "stream_id and runner are required")
	}
	go func() {
		var message string
		defer func() {
			if recovered := recover(); recovered != nil {
				message = fmt.Sprintf("stream orchestration panic: %v", recovered)
			}
			if closeStream != nil {
				closeStream(streamID, message)
			}
		}()
		if err := runner(ctx, req.ExecutorRequest, req.HostCallbackID, streamID); err != nil {
			message = err.Error()
		}
	}()
	return map[string]any{"headers": http.Header{"Content-Type": {"text/event-stream"}}}, nil
}
