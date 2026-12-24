// Package mcp serves a read-only Model Context Protocol server over
// Streamable HTTP (POST-only JSON-RPC 2.0) for Sandwitches.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/martynvdijke/sandwitches-go/internal/middleware"
	"gorm.io/gorm"
)

const (
	ServerName    = "sandwitches"
	ServerVersion = "1.0.0"

	mcpLegacyProtocol   = "2025-11-25"
	mcpMaxRequestBody   = 4 << 20 // 4 MiB
	mcpDefaultListLimit = 50
	mcpMaxListLimit     = 200
)

// mcpSupportedProtocols lists the MCP protocol revisions accepted during the
// initialize handshake, newest last.
var mcpSupportedProtocols = []string{
	"2024-11-05",
	"2025-03-26",
	"2025-06-18",
	"2025-11-25",
}

var rpcNullID = json.RawMessage("null")

// Handler serves the read-only MCP endpoint backed by the Sandwitches
// database. It never writes to the database.
type Handler struct {
	db *gorm.DB
}

// NewHandler builds an MCP handler over db.
func NewHandler(db *gorm.DB) *Handler {
	return &Handler{db: db}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func rpcErrorResponse(status int, id json.RawMessage, code int, message string) (int, rpcResponse) {
	if len(id) == 0 {
		id = rpcNullID
	}
	return status, rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message},
	}
}

func mcpSupportedProtocol(version string) bool {
	for _, v := range mcpSupportedProtocols {
		if v == version {
			return true
		}
	}
	return false
}

// mcpNegotiateProtocol picks the protocol revision for a request: the
// client's version during initialize when supported, otherwise the legacy
// revision this server speaks by default.
func mcpNegotiateProtocol(req rpcRequest) string {
	if req.Method == "initialize" && len(req.Params) > 0 {
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &params) == nil && mcpSupportedProtocol(params.ProtocolVersion) {
			return params.ProtocolVersion
		}
	}
	return mcpLegacyProtocol
}

// Handle is the HTTP entry point for POST /api/mcp. It accepts JSON-RPC 2.0
// requests and notifications over Streamable HTTP; other HTTP methods return
// 405 with Allow: POST. Authentication is expected to have run in MCPAuth.
func (h *Handler) Handle(c *gin.Context) {
	if c.Request.Method != http.MethodPost {
		c.Header("Allow", "POST")
		c.JSON(http.StatusMethodNotAllowed, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32600, Message: "method not allowed; use POST"},
		})
		return
	}

	principal := middleware.GetMCPPrincipal(c)
	if principal == nil {
		c.Header("WWW-Authenticate", "Bearer")
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusUnauthorized, rpcResponse{
			JSONRPC: "2.0",
			ID:      rpcNullID,
			Error:   &rpcError{Code: -32001, Message: "unauthorized"},
		})
		return
	}

	body, err := io.ReadAll(io.LimitReader(c.Request.Body, mcpMaxRequestBody+1))
	if err != nil {
		status, resp := rpcErrorResponse(http.StatusBadRequest, nil, -32700, "failed to read request body")
		c.JSON(status, resp)
		return
	}
	if len(body) > mcpMaxRequestBody {
		status, resp := rpcErrorResponse(http.StatusRequestEntityTooLarge, nil, -32600, "request body too large")
		c.JSON(status, resp)
		return
	}

	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		status, resp := rpcErrorResponse(http.StatusBadRequest, nil, -32600, "JSON-RPC batch requests are not supported")
		c.JSON(status, resp)
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		status, resp := rpcErrorResponse(http.StatusBadRequest, nil, -32700, "parse error")
		c.JSON(status, resp)
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		status, resp := rpcErrorResponse(http.StatusBadRequest, req.ID, -32600, "invalid JSON-RPC request")
		c.JSON(status, resp)
		return
	}

	c.Header("MCP-Protocol-Version", mcpNegotiateProtocol(req))
	c.Header("Cache-Control", "no-store")

	// JSON-RPC notifications carry no id and expect no response body.
	if len(req.ID) == 0 {
		c.Status(http.StatusAccepted)
		c.Writer.WriteHeaderNow()
		return
	}

	result, rpcErr := h.dispatch(c.Request.Context(), principal, req)
	if rpcErr != nil {
		c.JSON(http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr})
		return
	}
	c.JSON(http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result})
}

func (h *Handler) dispatch(ctx context.Context, principal *middleware.MCPPrincipal, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		version := mcpNegotiateProtocol(req)
		return map[string]any{
			"protocolVersion": version,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    ServerName,
				"version": ServerVersion,
			},
			"instructions": "Read-only access to the Sandwitches recipe catalog, tags, orders (operator scope sees all orders) and aggregate statistics. Use list_recipes to search recipes by text or tag, get_recipe for full ingredients and instructions, list_tags for tags, list_orders for orders, recipe_of_the_day for today's deterministic pick, and get_stats for counts. All tools are read-only and never modify data.",
		}, nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		return map[string]any{"tools": toolDefinitions()}, nil

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return nil, &rpcError{Code: -32602, Message: "tools/call requires a tool name"}
		}
		if !toolExists(params.Name) {
			return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", params.Name)}
		}
		result, err := h.callTool(ctx, principal, params.Name, params.Arguments)
		if err != nil {
			return toolErrorResult(err.Error()), nil
		}
		return toolResult(result), nil

	case "notifications/initialized", "notifications/cancelled":
		return map[string]any{}, nil

	default:
		if strings.HasPrefix(req.Method, "notifications/") {
			return map[string]any{}, nil
		}
		return nil, &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}
}

func toolErrorResult(message string) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": message}},
		"isError": true,
	}
}

func toolResult(v any) map[string]any {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolErrorResult("failed to encode tool result")
	}
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(b)}},
		"structuredContent": v,
	}
}

// decodeArgs parses tools/call arguments into dst. Arguments must be a JSON
// object (or omitted/null) and may only contain fields dst declares.
func decodeArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("invalid tool arguments: expected a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid tool arguments: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("invalid tool arguments: unexpected trailing data")
	}
	return nil
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return mcpDefaultListLimit
	}
	if limit > mcpMaxListLimit {
		return mcpMaxListLimit
	}
	return limit
}

func validatePaging(limit, offset int) error {
	if limit < 0 {
		return fmt.Errorf("limit must be >= 0")
	}
	if offset < 0 {
		return fmt.Errorf("offset must be >= 0")
	}
	return nil
}

func (h *Handler) callTool(ctx context.Context, principal *middleware.MCPPrincipal, name string, rawArgs json.RawMessage) (any, error) {
	switch name {
	case "list_recipes":
		return h.toolListRecipes(ctx, principal, rawArgs)
	case "get_recipe":
		return h.toolGetRecipe(ctx, principal, rawArgs)
	case "list_tags":
		return h.toolListTags(ctx, principal, rawArgs)
	case "list_orders":
		return h.toolListOrders(ctx, principal, rawArgs)
	case "recipe_of_the_day":
		return h.toolRecipeOfTheDay(ctx, principal, rawArgs)
	case "get_stats":
		return h.toolGetStats(ctx, principal, rawArgs)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func logQueryError(tool string, err error) {
	log.Printf("mcp: %s: %v", tool, err)
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
