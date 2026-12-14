package worker

import (
	"context"
	"strings"
	"testing"

	"github.com/reyansh7/Forge/internal/queue"
)

type panicHandler struct{}

func (panicHandler) Handle(context.Context, queue.Job) error { panic("boom") }

func TestHandleSafelyContainsPanic(t *testing.T) {
	err := handleSafely(context.Background(), panicHandler{}, queue.Job{})
	if err == nil || !strings.Contains(err.Error(), "job panicked: boom") {
		t.Fatalf("err = %v", err)
	}
}
