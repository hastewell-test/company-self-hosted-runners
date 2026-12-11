package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/actions/scaleset"
)

const (
	actionsServicePathStart = "_apis"
	scaleSetsOnGitHub       = "runnerscalesets"
	runnersOnGitHub         = "agents"
	runnerGroupsOnGitHub    = "runnergroups"
)

func scaleSetIsGoneFromGitHub(err error, scaleSetID int) bool {
	return gitHubAnsweredNotFoundAbout(err, scaleSetsOnGitHub, scaleSetID)
}

func runnerIsGoneFromGitHub(err error, runnerID int) bool {
	return gitHubAnsweredNotFoundAbout(err, runnersOnGitHub, runnerID)
}

func gitHubAnsweredNotFoundAbout(err error, collection string, id int) bool {
	if !errors.Is(err, scaleset.NotFoundError) && !errors.Is(err, scaleset.RunnerNotFoundError) {
		return false
	}
	answer := gitHubAnswerOf(err)
	if answer == nil {
		return false
	}
	afterCollection, found := actionsServicePathAfter(answer.Request, collection)
	return found && len(afterCollection) > 0 && afterCollection[0] == strconv.Itoa(id)
}

func runnerGroupIsMissing(err error) bool {
	answer := gitHubAnswerOf(err)
	if answer == nil || answer.StatusCode != http.StatusOK {
		return false
	}
	if _, found := actionsServicePathAfter(answer.Request, runnerGroupsOnGitHub); !found {
		return false
	}
	body, err := io.ReadAll(answer.Body)
	if err != nil {
		return false
	}
	var groups scaleset.RunnerGroupList
	return json.Unmarshal(bytes.TrimPrefix(body, utf8ByteOrderMark), &groups) == nil && groups.Count == 0
}

var utf8ByteOrderMark = []byte("\uFEFF")

func gitHubAnswerOf(err error) *http.Response {
	var failed *scaleset.RequestResponseError
	if !errors.As(err, &failed) || failed.Response == nil || failed.Response.Request == nil {
		return nil
	}
	return failed.Response
}

func actionsServicePathAfter(request *http.Request, collection string) (rest []string, found bool) {
	segments := strings.Split(strings.Trim(request.URL.Path, "/"), "/")
	start := slices.Index(segments, actionsServicePathStart)
	if start < 0 {
		return nil, false
	}
	at := slices.Index(segments[start:], collection)
	if at < 0 {
		return nil, false
	}
	return segments[start+at+1:], true
}
