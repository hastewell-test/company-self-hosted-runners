package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
)

type composeEvent struct {
	ID       string `json:"id"`
	ParentID string `json:"parent_id"`
	Status   string `json:"status"`
	Text     string `json:"text"`
	Details  string `json:"details"`
	Current  int64  `json:"current"`
	Total    int64  `json:"total"`
	Percent  int    `json:"percent"`
	Error    any    `json:"error"`
	Message  string `json:"message"`
	Level    string `json:"level"`
	Msg      string `json:"msg"`
}

const longestComposeLine = 1 << 20

func followComposeProgress(events io.Reader, project string, progressed func()) (failure string) {
	defer io.Copy(io.Discard, events)
	lastOfResource := map[string]composeEvent{}
	lines := bufio.NewScanner(events)
	lines.Buffer(nil, longestComposeLine)
	for lines.Scan() {
		var e composeEvent
		err := json.Unmarshal(lines.Bytes(), &e)
		switch {
		case err == nil && e.Error == true:
			failure = e.Message
			continue
		case err == nil && e.ID == "" && e.Level != "":
			log.Log(context.Background(), levelOfComposeLog(e.Level), "Compose: "+e.Msg, "project", project)
			continue
		case err != nil || e.ID == "":
			log.Warn("Compose wrote a line the controller cannot read", "project", project, "line", lines.Text())
			continue
		}
		if last, seen := lastOfResource[e.ID]; seen && last == e {
			continue
		}
		lastOfResource[e.ID] = e
		progressed()
		if e.ParentID == "" {
			logComposeEvent(project, e)
		}
	}
	if err := lines.Err(); err != nil {
		log.Warn("could not read further what Compose wrote", "project", project, "error", err)
	}
	return failure
}

func logComposeEvent(project string, e composeEvent) {
	attributes := []any{"project", project, "resource", e.ID, "state", e.Text}
	if e.Details != "" {
		attributes = append(attributes, "details", e.Details)
	}
	log.Info("Compose reports a step of starting a runner project", attributes...)
}

func levelOfComposeLog(level string) slog.Level {
	switch level {
	case "debug", "trace":
		return slog.LevelDebug
	case "warning":
		return slog.LevelWarn
	case "error", "fatal", "panic":
		return slog.LevelError
	}
	return slog.LevelInfo
}
