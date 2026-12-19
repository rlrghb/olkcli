package graphapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// These exercise the input-validation paths, which run before any network call,
// so a zero Client (nil inner) is sufficient.

func TestGetMessagesBatch_Validation(t *testing.T) {
	t.Parallel()
	c := &Client{}
	ctx := context.Background()

	if _, err := c.GetMessagesBatch(ctx, "", nil, MessageBodyDefault); err == nil {
		t.Error("expected error for empty id list")
	}
	many := make([]string, maxBatchMessages+1)
	for i := range many {
		many[i] = "AAA"
	}
	if _, err := c.GetMessagesBatch(ctx, "", many, MessageBodyDefault); err == nil || !strings.Contains(err.Error(), "max") {
		t.Errorf("expected max-batch error, got %v", err)
	}
	if _, err := c.GetMessagesBatch(ctx, "", []string{"bad id with spaces"}, MessageBodyDefault); err == nil {
		t.Error("expected invalid-id error")
	}
}

func TestListThread_Validation(t *testing.T) {
	t.Parallel()
	c := &Client{}
	if _, err := c.ListThread(context.Background(), "", "", 50, MessageBodyDefault); err == nil {
		t.Error("expected error for empty conversation id")
	}
	// A quote can't pass validateID, so OData injection is impossible.
	if _, err := c.ListThread(context.Background(), "", "x' or '1'='1", 50, MessageBodyDefault); err == nil {
		t.Error("expected invalid-id error for quote-bearing conversation id")
	}
}

func decodeBatchRequestIDs(t *testing.T, req *http.Request) []string {
	t.Helper()
	var payload struct {
		Requests []struct {
			ID string `json:"id"`
		} `json:"requests"`
	}
	data, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("reading batch request: %v", err)
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("decoding batch request: %v\n%s", err, data)
	}
	ids := make([]string, 0, len(payload.Requests))
	for _, r := range payload.Requests {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestGetMessagesBatch_FailsOnThrottledStep(t *testing.T) {
	t.Parallel()
	client := testGraphClient(t, func(req *http.Request) *http.Response {
		stepIDs := decodeBatchRequestIDs(t, req)
		if len(stepIDs) != 2 {
			t.Fatalf("batch request count = %d, want 2", len(stepIDs))
		}
		return graphJSONResponse(req, fmt.Sprintf(`{"responses":[
			{"id":%q,"status":200,"headers":{"Content-Type":"application/json"},"body":{"id":"one","subject":"First"}},
			{"id":%q,"status":429,"headers":{"Content-Type":"application/json","Retry-After":"5"},"body":{"error":{"code":"TooManyRequests","message":"Too many requests"}}}
		]}`, stepIDs[0], stepIDs[1]))
	})

	messages, err := client.GetMessagesBatch(context.Background(), "", []string{"one", "two"}, MessageBodyDefault)
	if err == nil {
		t.Fatalf("GetMessagesBatch() error = nil, want 429 throttle failure")
	}
	for _, want := range []string{"two", "throttled", "429", "Retry-After: 5"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("GetMessagesBatch() error = %q, want substring %q", err.Error(), want)
		}
	}
	if messages != nil {
		t.Errorf("GetMessagesBatch() messages = %#v, want nil on throttled step", messages)
	}
}

func TestGetMessagesBatch_FailsOnServerErrorStep(t *testing.T) {
	t.Parallel()
	for _, status := range []int{
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout,
	} {
		t.Run(fmt.Sprintf("HTTP_%d", status), func(t *testing.T) {
			client := testGraphClient(t, func(req *http.Request) *http.Response {
				stepIDs := decodeBatchRequestIDs(t, req)
				if len(stepIDs) != 2 {
					t.Fatalf("batch request count = %d, want 2", len(stepIDs))
				}
				return graphJSONResponse(req, fmt.Sprintf(`{"responses":[
					{"id":%q,"status":200,"headers":{"Content-Type":"application/json"},"body":{"id":"one","subject":"First"}},
					{"id":%q,"status":%d,"headers":{"Content-Type":"application/json"},"body":{"error":{"code":"ErrorInternalServerError","message":"Try again later"}}}
				]}`, stepIDs[0], stepIDs[1], status))
			})

			messages, err := client.GetMessagesBatch(context.Background(), "", []string{"one", "two"}, MessageBodyDefault)
			if err == nil {
				t.Fatalf("GetMessagesBatch() error = nil, want HTTP %d failure", status)
			}
			for _, want := range []string{"two", fmt.Sprintf("%d", status)} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("GetMessagesBatch() error = %q, want substring %q", err.Error(), want)
				}
			}
			if messages != nil {
				t.Errorf("GetMessagesBatch() messages = %#v, want nil on HTTP %d step", messages, status)
			}
		})
	}
}

func TestGetMessagesBatch_FailsOnMissingStepResponse(t *testing.T) {
	t.Parallel()
	client := testGraphClient(t, func(req *http.Request) *http.Response {
		stepIDs := decodeBatchRequestIDs(t, req)
		if len(stepIDs) != 2 {
			t.Fatalf("batch request count = %d, want 2", len(stepIDs))
		}
		return graphJSONResponse(req, fmt.Sprintf(`{"responses":[
			{"id":%q,"status":200,"headers":{"Content-Type":"application/json"},"body":{"id":"one","subject":"First"}}
		]}`, stepIDs[0]))
	})

	messages, err := client.GetMessagesBatch(context.Background(), "", []string{"one", "two"}, MessageBodyDefault)
	if err == nil || !strings.Contains(err.Error(), "missing response status") {
		t.Fatalf("GetMessagesBatch() error = %v, want missing response status error", err)
	}
	if messages != nil {
		t.Errorf("GetMessagesBatch() messages = %#v, want nil on missing step", messages)
	}
}

func TestGetMessagesBatch_FailsOnTimeoutStep(t *testing.T) {
	t.Parallel()
	client := testGraphClient(t, func(req *http.Request) *http.Response {
		stepIDs := decodeBatchRequestIDs(t, req)
		if len(stepIDs) != 2 {
			t.Fatalf("batch request count = %d, want 2", len(stepIDs))
		}
		return graphJSONResponse(req, fmt.Sprintf(`{"responses":[
			{"id":%q,"status":200,"headers":{"Content-Type":"application/json"},"body":{"id":"one","subject":"First"}},
			{"id":%q,"status":408,"headers":{"Content-Type":"application/json"},"body":{"error":{"code":"RequestTimeout","message":"Request timed out"}}}
		]}`, stepIDs[0], stepIDs[1]))
	})

	messages, err := client.GetMessagesBatch(context.Background(), "", []string{"one", "two"}, MessageBodyDefault)
	if err == nil {
		t.Fatalf("GetMessagesBatch() error = nil, want 408 timeout failure")
	}
	for _, want := range []string{"two", "timed out", "408"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("GetMessagesBatch() error = %q, want substring %q", err.Error(), want)
		}
	}
	if messages != nil {
		t.Errorf("GetMessagesBatch() messages = %#v, want nil on 408 step", messages)
	}
}

func TestGetMessagesBatch_FailsOnUnauthorizedStep(t *testing.T) {
	t.Parallel()
	client := testGraphClient(t, func(req *http.Request) *http.Response {
		stepIDs := decodeBatchRequestIDs(t, req)
		return graphJSONResponse(req, fmt.Sprintf(`{"responses":[
			{"id":%q,"status":200,"headers":{"Content-Type":"application/json"},"body":{"id":"one","subject":"First"}},
			{"id":%q,"status":401,"headers":{"Content-Type":"application/json"},"body":{"error":{"code":"InvalidAuthenticationToken","message":"Unauthorized"}}}
		]}`, stepIDs[0], stepIDs[1]))
	})

	messages, err := client.GetMessagesBatch(context.Background(), "", []string{"one", "two"}, MessageBodyDefault)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("GetMessagesBatch() error = %v, want 401 unauthorized error", err)
	}
	if messages != nil {
		t.Errorf("GetMessagesBatch() messages = %#v, want nil on 401 step", messages)
	}
}

func TestGetMessagesBatch_SkipsNotFoundAndForbiddenSteps(t *testing.T) {
	t.Parallel()
	client := testGraphClient(t, func(req *http.Request) *http.Response {
		stepIDs := decodeBatchRequestIDs(t, req)
		if len(stepIDs) != 3 {
			t.Fatalf("batch request count = %d, want 3", len(stepIDs))
		}
		return graphJSONResponse(req, fmt.Sprintf(`{"responses":[
			{"id":%q,"status":200,"headers":{"Content-Type":"application/json"},"body":{"id":"one","subject":"First"}},
			{"id":%q,"status":404,"headers":{"Content-Type":"application/json"},"body":{"error":{"code":"ErrorItemNotFound","message":"Not found"}}},
			{"id":%q,"status":403,"headers":{"Content-Type":"application/json"},"body":{"error":{"code":"ErrorAccessDenied","message":"Access denied"}}}
		]}`, stepIDs[0], stepIDs[1], stepIDs[2]))
	})

	messages, err := client.GetMessagesBatch(context.Background(), "", []string{"one", "missing", "forbidden"}, MessageBodyDefault)
	if err != nil {
		t.Fatalf("GetMessagesBatch() error = %v, want best-effort skip for 404/403", err)
	}
	if len(messages) != 1 || messages[0].ID != "one" {
		t.Fatalf("GetMessagesBatch() messages = %#v, want only message \"one\"", messages)
	}
}

func TestGetMessagesBatch_FailsWhenAllStepsNotFound(t *testing.T) {
	t.Parallel()
	client := testGraphClient(t, func(req *http.Request) *http.Response {
		stepIDs := decodeBatchRequestIDs(t, req)
		return graphJSONResponse(req, fmt.Sprintf(`{"responses":[
			{"id":%q,"status":404,"headers":{"Content-Type":"application/json"},"body":{"error":{"code":"ErrorItemNotFound","message":"Not found"}}},
			{"id":%q,"status":404,"headers":{"Content-Type":"application/json"},"body":{"error":{"code":"ErrorItemNotFound","message":"Not found"}}}
		]}`, stepIDs[0], stepIDs[1]))
	})

	messages, err := client.GetMessagesBatch(context.Background(), "", []string{"missing1", "missing2"}, MessageBodyDefault)
	if err == nil || !strings.Contains(err.Error(), "all 2 ids failed or were not found") {
		t.Fatalf("GetMessagesBatch() error = %v, want all-failed error", err)
	}
	if messages != nil {
		t.Errorf("GetMessagesBatch() messages = %#v, want nil when all steps are 404", messages)
	}
}

func TestGetMessagesBatch_FailsOnThrottledStepWithBodyPreference(t *testing.T) {
	t.Parallel()
	client := testGraphClient(t, func(req *http.Request) *http.Response {
		stepIDs := decodeBatchRequestIDs(t, req)
		return graphJSONResponse(req, fmt.Sprintf(`{"responses":[
			{"id":%q,"status":200,"headers":{"Content-Type":"application/json","Preference-Applied":"outlook.body-content-type=\"text\""},"body":{"id":"one","body":{"contentType":"text","content":"First"}}},
			{"id":%q,"status":429,"headers":{"Content-Type":"application/json"},"body":{"error":{"code":"TooManyRequests","message":"Too many requests"}}}
		]}`, stepIDs[0], stepIDs[1]))
	})

	messages, err := client.GetMessagesBatch(context.Background(), "", []string{"one", "two"}, MessageBodyText)
	if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "throttled") {
		t.Fatalf("GetMessagesBatch() error = %v, want 429 throttled error", err)
	}
	if messages != nil {
		t.Errorf("GetMessagesBatch() messages = %#v, want nil on throttled step", messages)
	}
}
