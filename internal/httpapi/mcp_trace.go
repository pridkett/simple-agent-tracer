package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"regexp"
	"strconv"

	"github.com/pridkett/simple_agent_tracer/internal/query"
	"github.com/pridkett/simple_agent_tracer/internal/storage"
)

type traceInput struct {
	TraceID string `json:"traceId" jsonschema:"32 lowercase hex digits from trace_id."`
	Limit   *int   `json:"limit,omitempty" jsonschema:"Maximum spans per page (1 to 50)."`
	Cursor  string `json:"cursor,omitempty" jsonschema:"nextCursor from the previous page of this trace."`
}

type spanInput struct {
	TraceID string `json:"traceId" jsonschema:"32 lowercase hex digits from trace_id."`
	SpanID  string `json:"spanId" jsonschema:"16 lowercase hex digits from span_id or a trace span's id."`
}

var traceIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type traceResult struct {
	Trace      entity            `json:"trace"`
	Spans      []storage.SpanRow `json:"spans"`
	NextCursor string            `json:"nextCursor,omitempty"`
}

func (a *API) traceMCP(ctx context.Context, access query.ModelAccess, input traceInput) (any, error) {
	if !access.Content {
		return nil, query.ErrContentAccess
	}
	if !traceIDPattern.MatchString(input.TraceID) {
		return nil, fmt.Errorf("%w: invalid traceId", storage.ErrInvalid)
	}
	values := url.Values{"cursor": {input.Cursor}}
	if input.Limit != nil {
		values.Set("limit", strconv.Itoa(*input.Limit))
	}
	limit, after, err := query.Pagination(values)
	if err != nil || limit > 50 || after != nil && (after.Trace != input.TraceID || !spanFocus.MatchString(after.Trace+"."+after.ID)) {
		return nil, fmt.Errorf("%w: invalid trace cursor or limit", storage.ErrInvalid)
	}
	project, err := a.Store.Project(ctx, access.ProjectID)
	if err != nil {
		return nil, err
	}
	entry, err := a.Store.Entry(ctx, project.ID, "traces", input.TraceID)
	if err != nil {
		return nil, err
	}
	summary, err := a.summarize(ctx, project, "traces", entry)
	if err != nil {
		return nil, err
	}
	rows, next, err := a.Store.TracePage(ctx, project.ID, input.TraceID, after, limit, mcpPageBytes)
	if err != nil {
		return nil, err
	}
	result := traceResult{Trace: summary, Spans: rows}
	if next != nil {
		result.NextCursor = query.Cursor(*next)
	}
	return result, nil
}

func (a *API) spanMCP(ctx context.Context, access query.ModelAccess, input spanInput) (any, error) {
	if !access.Content {
		return nil, query.ErrContentAccess
	}
	if !spanFocus.MatchString(input.TraceID + "." + input.SpanID) {
		return nil, fmt.Errorf("%w: invalid traceId or spanId", storage.ErrInvalid)
	}
	rows, err := a.Store.SpanRows(ctx, access.ProjectID, "traces", input.TraceID, "", input.SpanID, nil, 1)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, sql.ErrNoRows
	}
	return rows[0], nil
}
