package diagnostics

import (
	"errors"
	"fmt"
	"testing"
)

type testDiagnosticError struct {
	msg    string
	code   int
	apiKey string
	cause  error
	self   error
	stack  string
}

func (e *testDiagnosticError) Error() string { return e.msg }

func (e *testDiagnosticError) DiagnosticName() string { return "TestDiagnosticError" }

func (e *testDiagnosticError) DiagnosticFields() map[string]any {
	fields := map[string]any{"code": e.code, "apiKey": e.apiKey}
	if e.cause != nil {
		fields["cause"] = e.cause
	}
	if e.self != nil {
		fields["self"] = e.self
	}
	if e.stack != "" {
		fields["stack"] = e.stack
	}
	return fields
}

func (e *testDiagnosticError) Unwrap() error { return e.cause }

type panickingError struct{}

func (panickingError) Error() string { panic("boom") }

func mustObject(t *testing.T, value any, label string) map[string]any {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("%s: got %T (%v), want map[string]any", label, value, value)
	}
	return object
}

func TestDescribeErrorStructuredAndBounded(t *testing.T) {
	four := &testDiagnosticError{msg: "four"}
	three := &testDiagnosticError{msg: "three", cause: four}
	two := &testDiagnosticError{msg: "two", cause: three}
	one := &testDiagnosticError{msg: "one", cause: two}
	root := &testDiagnosticError{
		msg:    "root",
		code:   503,
		apiKey: fmt.Sprintf("field-%d", len(t.Name())),
		stack:  "saved-stack",
		cause:  one,
	}

	described := mustObject(t, DescribeError(root), "root")
	if described["name"] != "TestDiagnosticError" {
		t.Fatalf("name = %v", described["name"])
	}
	if described["message"] != "root" {
		t.Fatalf("message = %v", described["message"])
	}
	if described["stack"] != "saved-stack" {
		t.Fatalf("stack = %v", described["stack"])
	}
	if described["code"] != 503 {
		t.Fatalf("code = %v", described["code"])
	}
	if described["apiKey"] != "[REDACTED]" {
		t.Fatal("diagnostic API key was not redacted")
	}

	firstCause := mustObject(t, described["cause"], "one")
	if firstCause["message"] != "one" {
		t.Fatalf("first cause = %v", firstCause["message"])
	}
	secondCause := mustObject(t, firstCause["cause"], "two")
	if secondCause["message"] != "two" {
		t.Fatalf("second cause = %v", secondCause["message"])
	}
	thirdCause := mustObject(t, secondCause["cause"], "three")
	if thirdCause["message"] != "three" {
		t.Fatalf("third cause = %v", thirdCause["message"])
	}
	if _, exists := thirdCause["cause"]; exists {
		t.Fatalf("cause chain must stop at depth 3: %#v", thirdCause)
	}
	if stack, ok := thirdCause["stack"].(string); !ok || stack == "" {
		t.Fatalf("nested error stack missing: %#v", thirdCause["stack"])
	}
}

func TestDescribeErrorMarksCycles(t *testing.T) {
	loop := &testDiagnosticError{msg: "loop"}
	loop.self = loop
	loop.cause = loop
	described := mustObject(t, DescribeError(loop), "loop")
	if described["self"] != "[Circular]" {
		t.Fatalf("self = %v", described["self"])
	}
	if described["cause"] != "[Circular]" {
		t.Fatalf("cause = %v", described["cause"])
	}
	if described["message"] != "loop" {
		t.Fatalf("message = %v", described["message"])
	}
}

func TestDescribeErrorWrapsAndSurvivesPanics(t *testing.T) {
	wrapped := fmt.Errorf("outer: %w", errors.New("inner"))
	described := mustObject(t, DescribeError(wrapped), "wrapped")
	if described["message"] != "outer: inner" {
		t.Fatalf("message = %v", described["message"])
	}
	cause := mustObject(t, described["cause"], "inner")
	if cause["message"] != "inner" {
		t.Fatalf("cause message = %v", cause["message"])
	}
	if stack, ok := described["stack"].(string); !ok || stack == "" {
		t.Fatalf("stack missing: %#v", described["stack"])
	}

	panicked := mustObject(t, DescribeError(panickingError{}), "panicking error")
	if panicked["message"] != "[error message unavailable]" {
		t.Fatalf("panicking message = %v", panicked["message"])
	}
	if pa, ok := panicked["stack"].(string); !ok || pa == "" {
		t.Fatalf("panicking stack missing")
	}
	if DescribeError(nil) != nil {
		t.Fatalf("DescribeError(nil) must be nil")
	}
}
