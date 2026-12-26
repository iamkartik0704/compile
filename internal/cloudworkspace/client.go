package cloudworkspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

func Request(ctx context.Context, origin, token, action, id string, submission *Submission) (Reply, error) {
	u, err := ParseOrigin(origin)
	if err != nil {
		return Reply{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	var body *bytes.Reader
	path, method := "/jobs", http.MethodGet
	switch action {
	case "submit":
		data, err := json.Marshal(submission)
		if err != nil || len(data) > submissionLimit {
			return Reply{}, errors.New("the cloud workspace snapshot exceeds 4 MiB")
		}
		body = bytes.NewReader(data)
		method = http.MethodPost
	case "get", "cancel":
		if !uuid.MatchString(id) {
			return Reply{}, errors.New("invalid cloud workspace task ID")
		}
		path += "/" + id
		if action == "cancel" {
			method = http.MethodDelete
		}
	case "list":
	default:
		return Reply{}, errors.New("invalid cloud workspace action")
	}
	if body == nil {
		body = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String()+path, body)
	if err != nil {
		return Reply{}, errors.New("could not prepare the cloud request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if action == "submit" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := networkClient.Do(req)
	if err != nil {
		return Reply{}, errors.New("could not reach Compile cloud workspace tasks")
	}
	if res.StatusCode >= 400 {
		defer res.Body.Close()
		var issue struct{ Error string }
		if err := json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&issue); err == nil && issue.Error != "" &&
			len(issue.Error) <= 300 && (submission == nil || submission.BYOK == nil ||
			submission.BYOK.Key == "" ||
			!strings.Contains(issue.Error, submission.BYOK.Key)) {
			return Reply{}, errors.New(issue.Error)
		}
		return Reply{}, errors.New("the cloud workspace service could not complete the request")
	}
	var reply Reply
	if action == "list" {
		err = decodeResponse(res, &reply.Jobs, 2<<20)
	} else {
		err = decodeResponse(res, &reply.Job, maxOutcome)
	}
	if err != nil {
		return Reply{}, errors.New("the cloud workspace service returned an invalid response")
	}
	return reply, nil
}

type Reply struct {
	Job  *Job  `json:"job,omitempty"`
	Jobs []Job `json:"jobs,omitempty"`
}
