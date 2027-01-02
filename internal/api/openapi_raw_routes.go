package api

import (
	"net/http"
	"reflect"
	"strconv"

	"github.com/danielgtaylor/huma/v2"
)

func registerRawRouteOpenAPI(humaAPI huma.API) {
	spec := humaAPI.OpenAPI()
	reg := spec.Components.Schemas
	errSchema := reg.Schema(reflect.TypeOf(huma.ErrorModel{}), true, "")
	userSchema := reg.Schema(reflect.TypeOf(UserDTO{}), true, "")
	scanReceiptSchema := reg.Schema(reflect.TypeOf(ScanReceiptResponse{}), true, "")
	scanRefundReceiptSchema := reg.Schema(reflect.TypeOf(ScanRefundReceiptResponse{}), true, "")
	importDraftSchema := reg.Schema(reflect.TypeOf(ImportDraftDTO{}), true, "")
	swInspectSchema := reg.Schema(reflect.TypeOf(SplitwiseInspectResponse{}), true, "")
	swParseSchema := reg.Schema(reflect.TypeOf(SplitwiseParseResponse{}), true, "")
	backupSchema := reg.Schema(reflect.TypeOf(GroupBackupExport{}), true, "")
	spendingExportSchema := reg.Schema(reflect.TypeOf(SpendingReportExport{}), true, "")
	ssePayloadSchema := reg.Schema(reflect.TypeOf(sseGroupEventPayload{}), true, "GroupEventPayload")

	registerOAuthAppsOpenAPIIfMissing(spec, reg, errSchema)

	spec.AddOperation(&huma.Operation{
		OperationID: "google-oauth-login",
		Method:      http.MethodGet,
		Path:        "/api/auth/google/login",
		Summary:     "Start Google OAuth sign-in",
		Description: "Sets a short-lived CSRF state cookie and redirects the browser to Google's OAuth 2.0 authorization endpoint.",
		Tags:        []string{"Auth"},
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"302": {
					Description: "Redirect to Google OAuth authorization endpoint",
					Headers: map[string]*huma.Param{
						"Location":   {Description: "Google OAuth authorization URL", Schema: &huma.Schema{Type: huma.TypeString, Format: "uri"}},
						"Set-Cookie": {Description: "Short-lived OAuth state cookie", Schema: &huma.Schema{Type: huma.TypeString}},
					},
				},
			},
			plainTextErrorResponses(http.StatusInternalServerError, http.StatusServiceUnavailable),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "google-oauth-callback",
		Method:      http.MethodGet,
		Path:        "/api/auth/google/callback",
		Summary:     "Handle Google OAuth callback",
		Description: "Validates OAuth state, exchanges the authorization code, checks ALLOWED_EMAILS, sets the session cookie, and redirects back to the app (or pending MCP OAuth consent).",
		Tags:        []string{"Auth"},
		Parameters: []*huma.Param{
			{Name: "state", In: "query", Required: true, Description: "CSRF state token matching the OAuth state cookie", Schema: &huma.Schema{Type: huma.TypeString}},
			{Name: "code", In: "query", Required: true, Description: "Authorization code returned by Google", Schema: &huma.Schema{Type: huma.TypeString}},
		},
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"302": {
					Description: "Redirect to / or pending /oauth/authorize consent screen",
					Headers: map[string]*huma.Param{
						"Location":   {Description: "Target application path", Schema: &huma.Schema{Type: huma.TypeString}},
						"Set-Cookie": {Description: "Authenticated HMAC-signed session cookie", Schema: &huma.Schema{Type: huma.TypeString}},
					},
				},
			},
			plainTextErrorResponses(
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusForbidden,
				http.StatusConflict,
				http.StatusInternalServerError,
				http.StatusBadGateway,
				http.StatusServiceUnavailable,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "upload-my-avatar",
		Method:      http.MethodPost,
		Path:        "/api/auth/me/avatar",
		Summary:     "Upload profile photo",
		Description: "Accepts a JPEG, PNG, or WebP image (max 2 MiB), strips metadata, stores it via StorageAdapter, and returns the updated user profile.",
		Tags:        []string{"Auth"},
		RequestBody: multipartRequestBody(
			[]string{"file"},
			map[string]*huma.Schema{
				"file": binaryFieldSchema("Profile photo image (JPEG, PNG, or WebP, max 2 MiB)"),
			},
		),
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"200": jsonResponse("Updated authenticated user profile", userSchema),
			},
			problemErrorResponses(
				errSchema,
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusRequestEntityTooLarge,
				http.StatusUnsupportedMediaType,
				http.StatusUnprocessableEntity,
				http.StatusTooManyRequests,
				http.StatusInternalServerError,
				http.StatusServiceUnavailable,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "get-user-avatar",
		Method:      http.MethodGet,
		Path:        "/api/users/{userId}/avatar",
		Summary:     "Get user profile photo",
		Description: "Streams a user's stored profile photo to themselves or another member who shares at least one group.",
		Tags:        []string{"Auth"},
		Parameters: []*huma.Param{
			pathStringParam("userId", "Target user identifier"),
		},
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"200": {
					Description: "Profile photo binary (private, max-age=300)",
					Content: map[string]*huma.MediaType{
						"image/jpeg": {Schema: binaryFieldSchema("JPEG profile photo")},
						"image/png":  {Schema: binaryFieldSchema("PNG profile photo")},
						"image/webp": {Schema: binaryFieldSchema("WebP profile photo")},
					},
				},
			},
			plainTextErrorResponses(
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusForbidden,
				http.StatusNotFound,
				http.StatusUnsupportedMediaType,
				http.StatusInternalServerError,
				http.StatusServiceUnavailable,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "get-attachment",
		Method:      http.MethodGet,
		Path:        "/api/attachments/{attachmentId}",
		Summary:     "Download or view receipt attachment",
		Description: "Streams a stored receipt attachment after verifying authenticated group membership. Served from chi wildcard route /api/attachments/* with traversal guards and sandboxed CSP.",
		Tags:        []string{"Attachments"},
		Parameters: []*huma.Param{
			pathStringParam("attachmentId", "Validated attachment filename identifier"),
		},
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"200": {
					Description: "Attachment binary stream (private, no-store)",
					Content: map[string]*huma.MediaType{
						"image/jpeg":               {Schema: binaryFieldSchema("JPEG receipt image")},
						"image/png":                {Schema: binaryFieldSchema("PNG receipt image")},
						"image/webp":               {Schema: binaryFieldSchema("WebP receipt image")},
						"application/pdf":          {Schema: binaryFieldSchema("PDF receipt document")},
						"application/octet-stream": {Schema: binaryFieldSchema("Fallback binary attachment")},
					},
				},
			},
			plainTextErrorResponses(
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusForbidden,
				http.StatusNotFound,
				http.StatusInternalServerError,
				http.StatusServiceUnavailable,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "stream-group-events",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/events",
		Summary:     "Subscribe to group live refresh events (SSE)",
		Description: "Opens a text/event-stream Server-Sent Events connection for authenticated group members. Emits `ready` immediately and `update` on revision changes, plus periodic heartbeat comments.",
		Tags:        []string{"Groups"},
		Parameters: []*huma.Param{
			pathStringParam("groupId", "Group identifier"),
			{Name: "since", In: "query", Description: "Optional last seen revision integer", Schema: &huma.Schema{Type: huma.TypeInteger, Format: "int64", Minimum: ptrFloat64(0)}},
			{Name: "epoch", In: "query", Description: "Optional server event hub epoch identifier", Schema: &huma.Schema{Type: huma.TypeString}},
			{Name: "Last-Event-ID", In: "header", Description: "Standard SSE resume revision header (takes precedence over since)", Schema: &huma.Schema{Type: huma.TypeString}},
		},
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"200": {
					Description: "Server-Sent Events stream (`ready` and `update` events carry JSON matching SseGroupEventPayload in `data:`)",
					Content: map[string]*huma.MediaType{
						"text/event-stream": {
							Schema: &huma.Schema{
								Type:        huma.TypeString,
								Description: "SSE stream with `id`, `event` (`ready` | `update`), and JSON `data` matching SseGroupEventPayload",
								Extensions:  map[string]any{"x-sse-event-schema": ssePayloadSchema},
							},
						},
					},
				},
			},
			plainTextErrorResponses(
				http.StatusUnauthorized,
				http.StatusForbidden,
				http.StatusNotFound,
				http.StatusInternalServerError,
				http.StatusServiceUnavailable,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "export-group",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/export",
		Summary:     "Export full group ledger",
		Description: "Downloads either a spreadsheet-friendly CSV or a lossless JSON backup (schema_version 2) for the group.",
		Tags:        []string{"Exports"},
		Parameters: []*huma.Param{
			pathStringParam("groupId", "Group identifier"),
			{Name: "format", In: "query", Required: true, Description: "Export format", Schema: &huma.Schema{Type: huma.TypeString, Enum: []any{"csv", "json"}}},
		},
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"200": {
					Description: "Group export attachment (max 50 MiB)",
					Content: map[string]*huma.MediaType{
						"text/csv":         {Schema: &huma.Schema{Type: huma.TypeString, Description: "CSV export document"}},
						"application/json": {Schema: backupSchema},
					},
				},
			},
			problemErrorResponses(
				errSchema,
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusForbidden,
				http.StatusNotFound,
				http.StatusRequestTimeout,
				http.StatusRequestEntityTooLarge,
				http.StatusInternalServerError,
				http.StatusServiceUnavailable,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "export-spending",
		Method:      http.MethodGet,
		Path:        "/api/groups/{groupId}/spending/export",
		Summary:     "Export filtered spending report",
		Description: "Downloads a CSV (default) or JSON spending report matching the active Spending tab period, scope, and filters.",
		Tags:        []string{"Spending"},
		Parameters: []*huma.Param{
			pathStringParam("groupId", "Group identifier"),
			{Name: "format", In: "query", Description: "Export format (defaults to csv)", Schema: &huma.Schema{Type: huma.TypeString, Enum: []any{"csv", "json"}, Default: "csv"}},
			{Name: "period", In: "query", Description: "Period granularity: rolling, month (default), quarter, year, or all_time", Schema: &huma.Schema{Type: huma.TypeString, Enum: []any{"rolling", "month", "quarter", "year", "all_time"}, MaxLength: ptrInt(16)}},
			{Name: "month", In: "query", Description: "Month formatted as YYYY-MM (used when period=month)", Schema: &huma.Schema{Type: huma.TypeString, MaxLength: ptrInt(7)}},
			{Name: "quarter", In: "query", Description: "Quarter formatted as YYYY-Q1 through YYYY-Q4 (used when period=quarter)", Schema: &huma.Schema{Type: huma.TypeString, MaxLength: ptrInt(7)}},
			{Name: "year", In: "query", Description: "Year formatted as YYYY (used when period=year)", Schema: &huma.Schema{Type: huma.TypeString, MaxLength: ptrInt(4)}},
			{Name: "days", In: "query", Description: "Rolling window length in days when period=rolling: 30 (default), 90, or 365", Schema: &huma.Schema{Type: huma.TypeInteger, Enum: []any{30, 90, 365}}},
			{Name: "to", In: "query", Description: "Inclusive end date YYYY-MM-DD when period=rolling (defaults to current UTC date)", Schema: &huma.Schema{Type: huma.TypeString, MaxLength: ptrInt(10)}},
			{Name: "scope", In: "query", Description: "Spending scope: group (default) or my_share", Schema: &huma.Schema{Type: huma.TypeString, MaxLength: ptrInt(16)}},
			{Name: "category", In: "query", Description: "Optional exact category filter (case-insensitive)", Schema: &huma.Schema{Type: huma.TypeString, MaxLength: ptrInt(40)}},
			{Name: "tag", In: "query", Description: "Optional exact tag filter (OR union; repeat for multiple; combinable with untagged=true)", Schema: &huma.Schema{Type: huma.TypeArray, MaxItems: ptrInt(50), Items: &huma.Schema{Type: huma.TypeString, MaxLength: ptrInt(64)}}},
			{Name: "untagged", In: "query", Description: "When true, include untagged expenses and linked refunds (combinable with tag via OR union)", Schema: &huma.Schema{Type: huma.TypeBoolean}},
			{Name: "involved_only", In: "query", Description: "When true in group scope, include only expenses where the caller is payer or participant", Schema: &huma.Schema{Type: huma.TypeBoolean}},
		},
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"200": {
					Description: "Scoped spending report attachment (max 50 MiB)",
					Content: map[string]*huma.MediaType{
						"text/csv":         {Schema: &huma.Schema{Type: huma.TypeString, Description: "CSV spending report"}},
						"application/json": {Schema: spendingExportSchema},
					},
				},
			},
			problemErrorResponses(
				errSchema,
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusForbidden,
				http.StatusNotFound,
				http.StatusRequestTimeout,
				http.StatusRequestEntityTooLarge,
				http.StatusUnprocessableEntity,
				http.StatusInternalServerError,
				http.StatusServiceUnavailable,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "scan-receipt",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/receipts/scan",
		Summary:     "Upload and scan receipt files",
		Description: "Accepts up to 10 JPEG, PNG, WebP, or PDF receipt files (10 MiB max per file, 14 MiB total), stores attachments, and optionally extracts merchant/line items via Gemini or mock mode.",
		Tags:        []string{"Receipts"},
		Parameters: []*huma.Param{
			pathStringParam("groupId", "Group identifier"),
		},
		RequestBody: multipartRequestBody(
			nil,
			map[string]*huma.Schema{
				"file":         binaryFieldSchema("Receipt file (JPEG, PNG, WebP, or PDF, max 10 MiB). Accepts repeated parts."),
				"files":        {Type: huma.TypeArray, Items: binaryFieldSchema("Receipt page file"), Description: "Additional or multi-page receipt files (max 10 files, 14 MiB total)"},
				"allow_gemini": {Type: huma.TypeBoolean, Default: true, Description: "When false, stores attachments without calling Gemini extraction"},
			},
		),
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"201": jsonResponse("Stored receipt attachment metadata and extracted fields", scanReceiptSchema),
			},
			problemErrorResponses(
				errSchema,
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusForbidden,
				http.StatusNotFound,
				http.StatusRequestTimeout,
				http.StatusRequestEntityTooLarge,
				http.StatusUnsupportedMediaType,
				http.StatusUnprocessableEntity,
				http.StatusTooManyRequests,
				http.StatusInternalServerError,
				http.StatusServiceUnavailable,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "scan-refund-receipt",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/expenses/{expenseId}/refunds/scan",
		Summary:     "Upload and scan refund receipt files",
		Description: "Accepts up to 10 JPEG, PNG, WebP, or PDF refund receipt files (10 MiB max per file, 14 MiB total), stores attachments, and optionally extracts refund details and matched parent items via Gemini or mock mode.",
		Tags:        []string{"Receipts"},
		Parameters: []*huma.Param{
			pathStringParam("groupId", "Group identifier"),
			pathStringParam("expenseId", "Parent expense identifier"),
		},
		RequestBody: multipartRequestBody(
			nil,
			map[string]*huma.Schema{
				"file":         binaryFieldSchema("Refund receipt file (JPEG, PNG, WebP, or PDF, max 10 MiB). Accepts repeated parts."),
				"files":        {Type: huma.TypeArray, Items: binaryFieldSchema("Refund receipt page file"), Description: "Additional or multi-page refund receipt files (max 10 files, 14 MiB total)"},
				"allow_gemini": {Type: huma.TypeBoolean, Default: true, Description: "When false, stores attachments without calling Gemini extraction"},
			},
		),
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"201": jsonResponse("Stored refund receipt attachment metadata and extracted refund fields", scanRefundReceiptSchema),
			},
			problemErrorResponses(
				errSchema,
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusForbidden,
				http.StatusNotFound,
				http.StatusRequestTimeout,
				http.StatusConflict,
				http.StatusRequestEntityTooLarge,
				http.StatusUnsupportedMediaType,
				http.StatusUnprocessableEntity,
				http.StatusTooManyRequests,
				http.StatusInternalServerError,
				http.StatusServiceUnavailable,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "parse-statement-import",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/imports/parse",
		Summary:     "Parse CSV or PDF statement into a private import draft",
		Description: "Parses an uploaded bank/card CSV or PDF strictly in memory (zero retention; raw bytes cleared before return) and creates a caller-private import draft.",
		Tags:        []string{"Imports"},
		Parameters: []*huma.Param{
			pathStringParam("groupId", "Target group identifier"),
		},
		RequestBody: multipartRequestBody(
			[]string{"file"},
			map[string]*huma.Schema{
				"file":             binaryFieldSchema("CSV or PDF statement file (max 10 MiB)"),
				"allow_gemini_pdf": {Type: huma.TypeBoolean, Default: true, Description: "Allow Gemini PDF fallback when local PDF parsing fails"},
			},
		),
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"201": jsonResponse("Created private import draft", importDraftSchema),
			},
			problemErrorResponses(
				errSchema,
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusPaymentRequired,
				http.StatusForbidden,
				http.StatusNotFound,
				http.StatusRequestTimeout,
				http.StatusConflict,
				http.StatusRequestEntityTooLarge,
				http.StatusUnsupportedMediaType,
				http.StatusUnprocessableEntity,
				http.StatusTooManyRequests,
				http.StatusInternalServerError,
				http.StatusBadGateway,
				http.StatusServiceUnavailable,
				http.StatusGatewayTimeout,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "inspect-splitwise-import",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/imports/splitwise/inspect",
		Summary:     "Inspect Splitwise JSON export",
		Description: "Parses a Splitwise JSON export strictly in memory and returns groups, friends, member mapping suggestions, and target-group history counts without creating a draft.",
		Tags:        []string{"Imports"},
		Parameters: []*huma.Param{
			pathStringParam("groupId", "Target group identifier"),
		},
		RequestBody: multipartRequestBody(
			[]string{"file"},
			map[string]*huma.Schema{
				"file": binaryFieldSchema("Splitwise JSON export file (max 20 MiB)"),
			},
		),
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"200": jsonResponse("Splitwise export summary and mapping suggestions", swInspectSchema),
			},
			problemErrorResponses(
				errSchema,
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusForbidden,
				http.StatusNotFound,
				http.StatusRequestTimeout,
				http.StatusRequestEntityTooLarge,
				http.StatusUnprocessableEntity,
				http.StatusTooManyRequests,
				http.StatusInternalServerError,
				http.StatusServiceUnavailable,
			),
		),
	})

	spec.AddOperation(&huma.Operation{
		OperationID: "parse-splitwise-import",
		Method:      http.MethodPost,
		Path:        "/api/groups/{groupId}/imports/splitwise/parse",
		Summary:     "Parse Splitwise JSON export into a private import draft",
		Description: "Parses a Splitwise JSON export strictly in memory with member mapping options and returns the created private import draft plus balance reconciliation preview.",
		Tags:        []string{"Imports"},
		Parameters: []*huma.Param{
			pathStringParam("groupId", "Target group identifier"),
		},
		RequestBody: multipartRequestBody(
			[]string{"file", "splitwise_group_id"},
			map[string]*huma.Schema{
				"file":                    binaryFieldSchema("Splitwise JSON export file (max 20 MiB)"),
				"splitwise_group_id":      {Type: huma.TypeInteger, Format: "int64", Minimum: ptrFloat64(0), Description: "Splitwise group ID to import (0 for non-group friend expenses)"},
				"friend_user_ids_json":    {Type: huma.TypeString, Description: "Optional JSON array of integer Splitwise friend user IDs (when splitwise_group_id=0)"},
				"member_mappings_json":    {Type: huma.TypeString, Description: "Optional JSON object mapping Splitwise user ID strings to {action, user_id?, name?}"},
				"include_settlements":     {Type: huma.TypeBoolean, Default: true, Description: "Include Splitwise settlement payments"},
				"include_opening_balance": {Type: huma.TypeBoolean, Default: true, Description: "Carry forward pre-cutoff balances as opening-balance rows"},
				"date_from":               {Type: huma.TypeString, Format: "date", Description: "Optional inclusive start date (YYYY-MM-DD)"},
				"date_to":                 {Type: huma.TypeString, Format: "date", Description: "Optional inclusive end date (YYYY-MM-DD)"},
			},
		),
		Responses: mergeOpenAPIResponses(
			map[string]*huma.Response{
				"201": jsonResponse("Created private import draft and balance preview", swParseSchema),
			},
			problemErrorResponses(
				errSchema,
				http.StatusBadRequest,
				http.StatusUnauthorized,
				http.StatusForbidden,
				http.StatusNotFound,
				http.StatusRequestTimeout,
				http.StatusConflict,
				http.StatusRequestEntityTooLarge,
				http.StatusUnprocessableEntity,
				http.StatusTooManyRequests,
				http.StatusInternalServerError,
				http.StatusServiceUnavailable,
			),
		),
	})
}

func registerOAuthAppsOpenAPIIfMissing(spec *huma.OpenAPI, reg huma.Registry, errSchema *huma.Schema) {
	if spec.Paths == nil || spec.Paths["/api/auth/oauth-apps"] == nil || spec.Paths["/api/auth/oauth-apps"].Get == nil {
		listBody := reg.Schema(reflect.TypeOf(oauthAppsOutput{}.Body), true, "OAuthAppsOutputBody")
		spec.AddOperation(&huma.Operation{
			OperationID: "list-oauth-apps",
			Method:      http.MethodGet,
			Path:        "/api/auth/oauth-apps",
			Summary:     "List connected AI apps",
			Description: "Lists active OAuth grants for the authenticated user without exposing token hashes or client secrets. Available when MCP is enabled.",
			Tags:        []string{"Auth"},
			Responses: map[string]*huma.Response{
				"200":     jsonResponse("OK", listBody),
				"default": problemResponse("Error", errSchema),
			},
		})
	}
	if spec.Paths == nil || spec.Paths["/api/auth/oauth-apps/{grantId}"] == nil || spec.Paths["/api/auth/oauth-apps/{grantId}"].Delete == nil {
		revokeBody := reg.Schema(reflect.TypeOf(revokeOAuthAppOutput{}.Body), true, "RevokeOAuthAppOutputBody")
		spec.AddOperation(&huma.Operation{
			OperationID: "revoke-oauth-app",
			Method:      http.MethodDelete,
			Path:        "/api/auth/oauth-apps/{grantId}",
			Summary:     "Revoke a connected AI app",
			Description: "Immediately revokes an active OAuth grant belonging to the authenticated user. Available when MCP is enabled.",
			Tags:        []string{"Auth"},
			Parameters: []*huma.Param{
				{Name: "grantId", In: "path", Required: true, Description: "OAuth grant ID to revoke", Schema: &huma.Schema{Type: huma.TypeString, MinLength: ptrInt(1), MaxLength: ptrInt(128)}},
			},
			Responses: map[string]*huma.Response{
				"200":     jsonResponse("OK", revokeBody),
				"default": problemResponse("Error", errSchema),
			},
		})
	}
}

func pathStringParam(name, desc string) *huma.Param {
	return &huma.Param{Name: name, In: "path", Required: true, Description: desc, Schema: &huma.Schema{Type: huma.TypeString}}
}

func binaryFieldSchema(desc string) *huma.Schema {
	return &huma.Schema{Type: huma.TypeString, Format: "binary", Description: desc}
}

func multipartRequestBody(required []string, props map[string]*huma.Schema) *huma.RequestBody {
	return &huma.RequestBody{
		Required: true,
		Content: map[string]*huma.MediaType{
			"multipart/form-data": {
				Schema: &huma.Schema{
					Type:       huma.TypeObject,
					Properties: props,
					Required:   required,
				},
			},
		},
	}
}

func jsonResponse(desc string, schema *huma.Schema) *huma.Response {
	return &huma.Response{
		Description: desc,
		Content:     map[string]*huma.MediaType{"application/json": {Schema: schema}},
	}
}

func problemResponse(desc string, errSchema *huma.Schema) *huma.Response {
	return &huma.Response{
		Description: desc,
		Content:     map[string]*huma.MediaType{"application/problem+json": {Schema: errSchema}},
	}
}

func problemErrorResponses(errSchema *huma.Schema, statuses ...int) map[string]*huma.Response {
	out := make(map[string]*huma.Response, len(statuses)+1)
	for _, st := range statuses {
		out[strconv.Itoa(st)] = problemResponse(http.StatusText(st), errSchema)
	}
	out["default"] = problemResponse("Error", errSchema)
	return out
}

func plainTextErrorResponses(statuses ...int) map[string]*huma.Response {
	out := make(map[string]*huma.Response, len(statuses))
	for _, st := range statuses {
		out[strconv.Itoa(st)] = &huma.Response{
			Description: http.StatusText(st),
			Content:     map[string]*huma.MediaType{"text/plain": {Schema: &huma.Schema{Type: huma.TypeString}}},
		}
	}
	return out
}

func mergeOpenAPIResponses(parts ...map[string]*huma.Response) map[string]*huma.Response {
	out := make(map[string]*huma.Response)
	for _, p := range parts {
		for k, v := range p {
			out[k] = v
		}
	}
	return out
}

func ptrInt(v int) *int             { return &v }
func ptrFloat64(v float64) *float64 { return &v }
