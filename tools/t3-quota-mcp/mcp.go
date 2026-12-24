package main

// Dual-framing MCP JSON-RPC 2.0 stdio transport: newline-delimited JSON and
// LSP-style Content-Length headers. Responses mirror the request's framing.
// Messages are built with `obj` (ordered) so key order matches the Python server.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const mcpCollectError = "quota cache unavailable; check server stderr for details"

const (
	framingLine   = "line"
	framingHeader = "header"

	// maxContentLength bounds a single framed message so a bogus header can't
	// make us allocate gigabytes. Real MCP requests here are a few hundred bytes.
	maxContentLength = 16 << 20
)

var supportedProtocols = []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"}

func mcpTools() []any {
	providerArray := func(desc string) obj {
		return obj{
			{"type", "array"},
			{"items", obj{{"type", "string"}, {"enum", SupportedProviders}}},
			{"description", desc},
		}
	}
	return []any{
		obj{
			{"name", "get_provider_quotas"},
			{"description", "Inspect subscription quota headroom (5h & weekly remaining %, reset timestamps, " +
				"staleness) and 5h local token usage across T3 Code agent harnesses (Claude, Codex, " +
				"Antigravity, Grok, OpenCode, Mistral Vibe, Cursor, Muse)."},
			{"inputSchema", obj{
				{"type", "object"},
				{"properties", obj{
					{"providers", providerArray("Optional subset of providers to inspect. Omit for all.")},
					{"allow_live_cli_probe", obj{
						{"type", "boolean"},
						{"default", true},
						{"description", "Allow one-shot official CLI status queries (agy/codex/muse) when disk caches are >15m stale."},
					}},
				}},
				{"additionalProperties", false},
			}},
		},
		obj{
			{"name", "recommend_available_providers"},
			{"description", "Rank T3 Code providers by remaining subscription quota headroom and flag " +
				"low/exhausted providers with their reset countdowns before delegating tasks."},
			{"inputSchema", obj{
				{"type", "object"},
				{"properties", obj{
					{"providers", providerArray("Optional subset of candidate providers.")},
					{"min_remaining_percent", obj{
						{"type", "number"},
						{"default", pyFloat(defaultMinRemaining)},
						{"description", "Minimum remaining % required across all windows to consider a provider eligible."},
					}},
					{"allow_live_cli_probe", obj{{"type", "boolean"}, {"default", true}}},
				}},
				{"additionalProperties", false},
			}},
		},
		obj{
			{"name", "check_dispatch_eligibility"},
			{"description", "Quota gate for orchestrators: which providers (and Antigravity pools) may receive a NEW task. " +
				"A target can start only if its 5-hour session window has more than session_min_remaining_percent left " +
				"and its weekly window more than weekly_min_remaining_percent. Blocked targets include eligible_again_at. " +
				"weekly_pace shows which plans are under-used (positive) or over-used (negative) for their weekly reset. " +
				"Never use this to stop running tasks."},
			{"inputSchema", obj{
				{"type", "object"},
				{"properties", obj{
					{"providers", providerArray("Optional subset of candidate providers. Omit for all.")},
					{"session_min_remaining_percent", obj{
						{"type", "number"},
						{"default", pyFloat(defaultSessionMin)},
						{"description", "New tasks need MORE than this % left in the 5-hour session window."},
					}},
					{"weekly_min_remaining_percent", obj{
						{"type", "number"},
						{"default", pyFloat(defaultWeeklyMin)},
						{"description", "New tasks need MORE than this % left in the weekly window."},
					}},
					{"detail", obj{
						{"type", "boolean"},
						{"default", false},
						{"description", "Include per-target windows and the age of the data. Set it before a start."},
					}},
					{"allow_live_cli_probe", obj{{"type", "boolean"}, {"default", true}}},
				}},
				{"additionalProperties", false},
			}},
		},
		obj{
			{"name", "choose_route"},
			{"description", "Preview an opt-in route check without booking a slot. Use the same first line at launch. " + jobHelp()},
			{"annotations", obj{{"readOnlyHint", true}}},
			{"inputSchema", obj{
				{"type", "object"},
				{"required", []string{"caller", "job"}},
				{"properties", obj{
					{"caller", obj{{"type", "string"}, {"description", "Your own quota target including pool"}}},
					{"job", obj{{"type", "string"}, {"description", "JOB line only"}}},
				}},
				{"additionalProperties", false},
			}},
		},
	}
}

// mcpInstructions is sent in the initialize result; MCP clients show it to
// every agent that has these tools.
const mcpInstructions = "Quota gate for every agent that starts work. Right before each start, " +
	"call check_dispatch_eligibility with detail: true. A NEW task for an existing thread is a start too. " +
	"Only start new tasks on targets listed in can_start, or on Mistral Vibe, which never reports quota. " + refreshRule +
	"The gate only filters: your project's own routing order still decides among eligible targets. " +
	"Prefer more headroom (can_start is sorted best first) only between otherwise equal options. " +
	"Never start a task on a blocked target " +
	"before its eligible_again_at. Never stop or interrupt a task that is already running because of quota: " +
	"a task started above the threshold is allowed to finish. Antigravity is gated per pool: " +
	"antigravity:gemini (Gemini models) and antigravity:claude-gpt (Claude and GPT models). " + paceRule

// errParse marks malformed input that should produce a -32700 response.
type errParse struct{ err error }

func (e errParse) Error() string { return e.err.Error() }

// readMCPMessage reads one JSON-RPC message. It returns the raw body and the
// framing it arrived in; io.EOF signals end of input, errParse a framing
// problem worth reporting (the stream stays usable), anything else is fatal.
func readMCPMessage(r *bufio.Reader) (json.RawMessage, string, error) {
	for {
		line, err := r.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, "", err
		}
		if len(line) == 0 && err != nil {
			return nil, "", io.EOF
		}
		stripped := bytes.TrimSpace(line)
		if len(stripped) == 0 {
			if err != nil {
				return nil, "", io.EOF
			}
			continue
		}

		if bytes.HasPrefix(bytes.ToLower(stripped), []byte("content-length:")) {
			n, convErr := strconv.Atoi(strings.TrimSpace(string(stripped[len("content-length:"):])))
			if convErr != nil || n < 0 {
				fmt.Fprintf(os.Stderr, "t3-quota-mcp: invalid Content-Length header: %q\n", stripped)
				return nil, framingHeader, errParse{errors.New("invalid Content-Length header")}
			}
			// Skip any further headers up to the blank separator line.
			for {
				hdr, herr := r.ReadBytes('\n')
				if herr != nil && !errors.Is(herr, io.EOF) {
					return nil, "", herr
				}
				if len(bytes.TrimRight(hdr, "\r\n")) == 0 || herr != nil {
					break
				}
			}
			if n == 0 { // Python treats an empty body as end of input
				return nil, "", io.EOF
			}
			if n > maxContentLength {
				// Drain the oversized body (bounded memory) so the stream stays in sync.
				if _, derr := io.CopyN(io.Discard, r, int64(n)); derr != nil {
					return nil, "", io.EOF
				}
				return nil, framingHeader, errParse{fmt.Errorf("Content-Length %d exceeds limit of %d bytes", n, maxContentLength)}
			}
			body := make([]byte, n)
			got, rerr := io.ReadFull(r, body)
			if errors.Is(rerr, io.ErrUnexpectedEOF) {
				// Truncated body: report it (like Python parsing the partial
				// read); the next read then hits EOF and the server exits.
				return nil, framingHeader, errParse{fmt.Errorf("truncated body: got %d of %d bytes", got, n)}
			}
			if rerr != nil {
				return nil, "", io.EOF
			}
			return body, framingHeader, nil
		}
		return stripped, framingLine, nil
	}
}

func writeMCPMessage(w io.Writer, payload any, framing string) error {
	body, err := marshalNoEscape(payload)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if framing == framingHeader {
		fmt.Fprintf(&buf, "Content-Length: %d\r\n\r\n", len(body))
		buf.Write(body)
	} else {
		buf.Write(body)
		buf.WriteByte('\n')
	}
	_, err = w.Write(buf.Bytes())
	if f, ok := w.(interface{ Flush() error }); ok && err == nil {
		err = f.Flush()
	}
	return err
}

type rpcRequest struct {
	ID     any             `json:"id"`
	Method any             `json:"method"`
	Params json.RawMessage `json:"params"`
}

func rpcResult(id any, result any) obj {
	if fields, ok := result.(obj); ok {
		result = append(fields, kv{"_meta", fingerprints()})
	}
	return obj{{"jsonrpc", "2.0"}, {"id", id}, {"result", result}}
}

func rpcError(id any, code int, msg string) obj {
	return obj{{"jsonrpc", "2.0"}, {"id", id}, {"error", obj{{"code", code}, {"message", msg}, {"data", fingerprints()}}}}
}

func toolText(id any, v any, isError bool) obj {
	return toolTextFmt(id, v, isError, false)
}

func toolTextFmt(id any, v any, isError, compact bool) obj {
	// Clients often display only content.text. Keep the existing top-level keys.
	if raw, err := marshalNoEscape(v); err == nil && len(raw) > 2 && raw[0] == '{' {
		meta, _ := marshalNoEscape(health())
		v = json.RawMessage(append(append(append(raw[:len(raw)-1], `,"route_health":`...), meta...), '}'))
	}
	text, err := marshalOutput(v, compact)
	if err != nil {
		fmt.Fprintf(os.Stderr, "t3-quota-mcp: encode output: %v\n", err)
		text, isError = []byte(`{"error":"failed to encode response"}`), true
	}
	return rpcResult(id, obj{
		{"content", []any{obj{{"type", "text"}, {"text", string(text)}}}},
		{"isError", isError},
	})
}

// handleMCPRequest dispatches one request with live CLI probes allowed when
// requested by the caller. A nil return means "no response" (notification).
func handleMCPRequest(body json.RawMessage) obj {
	return handleMCPRequestWithProbe(body, true)
}

func handleMCPRequestWithProbe(body json.RawMessage, allowLiveProbe bool) (resp obj) {
	var req rpcRequest
	if err := decodeLoose(body, &req); err != nil {
		// Valid JSON that is not an object (e.g. a batch array). Python
		// crashed here; we answer with Invalid Request and keep serving.
		fmt.Fprintf(os.Stderr, "t3-quota-mcp: invalid request: %v\n", err)
		return rpcError(nil, -32600, "Invalid Request")
	}
	if req.ID == nil {
		return nil // notification
	}
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "t3-quota-mcp: panic: %v\n", r)
			resp = toolText(req.ID, obj{{"error", "internal server error"}}, true)
		}
	}()

	var params map[string]any
	if len(req.Params) > 0 {
		var p any
		_ = decodeLoose(req.Params, &p)
		params, _ = asMap(p)
	}
	if params == nil {
		params = map[string]any{}
	}

	method := strOrEmpty(req.Method)
	switch method {
	case "initialize":
		proto := "2024-11-05"
		if client := strOrEmpty(params["protocolVersion"]); client != "" {
			for _, s := range supportedProtocols {
				if s == client {
					proto = client
				}
			}
		}
		return rpcResult(req.ID, obj{
			{"protocolVersion", proto},
			{"capabilities", obj{{"tools", obj{}}}},
			{"serverInfo", obj{{"name", ServerName}, {"version", ServerVersion}}},
			{"instructions", mcpInstructions},
		})
	case "ping":
		return rpcResult(req.ID, obj{})
	case "tools/list":
		return rpcResult(req.ID, obj{{"tools", mcpTools()}})
	case "tools/call":
		name := params["name"]
		args, _ := asMap(params["arguments"])
		if args == nil {
			args = map[string]any{}
		}
		var providers []string
		for _, p := range asList(args["providers"]) {
			if s, ok := p.(string); ok {
				providers = append(providers, s)
			}
		}
		allowProbe := allowLiveProbe
		if v, ok := args["allow_live_cli_probe"]; ok {
			allowProbe = allowLiveProbe && truthy(v)
		}

		switch name {
		case "choose_route":
			c := previewRoute(args)
			return toolText(req.ID, c, c.Plan == "")
		case "get_provider_quotas":
			report, err := collectQuotas(providers, allowProbe, nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "t3-quota-mcp: %v\n", err)
				return toolText(req.ID, obj{{"error", mcpCollectError}}, true)
			}
			return toolText(req.ID, report, false)
		case "recommend_available_providers":
			minRem := defaultMinRemaining
			if v, ok := args["min_remaining_percent"]; ok {
				f, ok := toFloat(v)
				if !ok {
					return rpcError(req.ID, -32602, "min_remaining_percent must be a number")
				}
				minRem = f
			}
			report, err := collectQuotas(providers, allowProbe, nil)
			if err != nil {
				fmt.Fprintf(os.Stderr, "t3-quota-mcp: %v\n", err)
				return toolText(req.ID, obj{{"error", mcpCollectError}}, true)
			}
			return toolText(req.ID, buildRoutingRecommendation(report, minRem), false)
		case "check_dispatch_eligibility":
			sessionMin, weeklyMin := defaultSessionMin, defaultWeeklyMin
			for key, dst := range map[string]*float64{
				"session_min_remaining_percent": &sessionMin,
				"weekly_min_remaining_percent":  &weeklyMin,
			} {
				if v, ok := args[key]; ok {
					f, ok := toFloat(v)
					if !ok {
						return rpcError(req.ID, -32602, key+" must be a number")
					}
					*dst = f
				}
			}
			report, err := collectQuotasWithin(providers, allowProbe, nil, 0) // read again before every start
			if err != nil {
				fmt.Fprintf(os.Stderr, "t3-quota-mcp: %v\n", err)
				return toolText(req.ID, obj{{"error", mcpCollectError}}, true)
			}
			// Compact: this tool is meant to be called every few minutes.
			return toolTextFmt(req.ID, buildDispatchReport(report, sessionMin, weeklyMin, truthy(args["detail"])), false, true)
		}
		return rpcError(req.ID, -32601, "Unknown tool: "+pyStr(name))
	}
	return rpcError(req.ID, -32601, "Method not found: "+pyStr(req.Method))
}

// pyStr renders a value like Python's f"{value}" (None for missing).
func pyStr(v any) string {
	if v == nil {
		return "None"
	}
	return toStr(v)
}

func serveMCPStdio(in io.Reader, out io.Writer) error {
	return serveMCPStdioWithProbe(in, out, true)
}

func serveMCPStdioWithProbe(in io.Reader, out io.Writer, allowLiveProbe bool) error {
	r := bufio.NewReaderSize(in, 64*1024)
	for {
		body, framing, err := readMCPMessage(r)
		if errors.Is(err, io.EOF) {
			return nil
		}
		var perr errParse
		if err != nil && !errors.As(err, &perr) {
			return err // real I/O error on stdin
		}
		if err == nil && !json.Valid(body) {
			err = errParse{errors.New("invalid JSON")}
		}
		if err != nil {
			if werr := writeMCPMessage(out, rpcError(nil, -32700, "Parse error: "+err.Error()), framing); werr != nil {
				return werr
			}
			continue
		}
		if resp := handleMCPRequestWithProbe(body, allowLiveProbe); resp != nil {
			if werr := writeMCPMessage(out, resp, framing); werr != nil {
				return werr
			}
		}
	}
}
