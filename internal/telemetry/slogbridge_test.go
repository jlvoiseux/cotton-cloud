package telemetry

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
)

func TestFanoutHandlerSendsToBothDestinations(t *testing.T) {
	var buf1, buf2 bytes.Buffer
	h1 := slog.NewTextHandler(&buf1, &slog.HandlerOptions{Level: slog.LevelInfo})
	h2 := slog.NewTextHandler(&buf2, &slog.HandlerOptions{Level: slog.LevelInfo})

	fanout := &FanoutHandler{handlers: []slog.Handler{h1, h2}}
	logger := slog.New(fanout)

	logger.Info("test message", "key", "value")

	if buf1.Len() == 0 {
		t.Fatal("first handler received no output")
	}
	if buf2.Len() == 0 {
		t.Fatal("second handler received no output")
	}
	if !bytes.Contains(buf1.Bytes(), []byte("test message")) {
		t.Error("first handler output missing message")
	}
	if !bytes.Contains(buf2.Bytes(), []byte("test message")) {
		t.Error("second handler output missing message")
	}
}

func TestFanoutHandlerEnabled(t *testing.T) {
	h1 := slog.NewTextHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: slog.LevelWarn})
	h2 := slog.NewTextHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: slog.LevelDebug})

	fanout := &FanoutHandler{handlers: []slog.Handler{h1, h2}}

	// Info is below Warn but above Debug — so at least one handler is enabled
	if !fanout.Enabled(context.Background(), slog.LevelInfo) {
		t.Error("should be enabled when at least one handler accepts the level")
	}
}

func TestFanoutHandlerWithAttrs(t *testing.T) {
	var buf bytes.Buffer
	h := slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})
	fanout := &FanoutHandler{handlers: []slog.Handler{h}}

	withAttrs := fanout.WithAttrs([]slog.Attr{slog.String("service", "test")})
	logger := slog.New(withAttrs)
	logger.Info("hello")

	if !bytes.Contains(buf.Bytes(), []byte("service=test")) {
		t.Error("attrs not propagated")
	}
}

func TestFanoutHandlerWithGroup(t *testing.T) {
	var buf bytes.Buffer
	h := slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})
	fanout := &FanoutHandler{handlers: []slog.Handler{h}}

	withGroup := fanout.WithGroup("mygroup")
	logger := slog.New(withGroup)
	logger.Info("hello", "key", "val")

	if !bytes.Contains(buf.Bytes(), []byte("mygroup.key=val")) {
		t.Errorf("group not propagated, got: %s", buf.String())
	}
}

func TestInstallSlogBridge(t *testing.T) {
	InstallSlogBridge(slog.LevelInfo)
	// Just verify it doesn't panic and slog is usable
	slog.Info("bridge test")
}
