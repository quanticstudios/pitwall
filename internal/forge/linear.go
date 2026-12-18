package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
)

// LinearURL is Linear's GraphQL endpoint.
const LinearURL = "https://api.linear.app/graphql"

var (
	// ErrNoLinear is LINEAR_API_KEY unset: there is nothing to ask.
	ErrNoLinear = errors.New("LINEAR_API_KEY is not set")
	// ErrLinearAuth is Linear refusing the key.
	ErrLinearAuth = errors.New("Linear refused LINEAR_API_KEY")
)

// linearQuery asks for the key holder's assigned issues that are neither
// done nor canceled, most recently updated first.
const linearQuery = `query { viewer { assignedIssues(first: 50, orderBy: updatedAt, filter: {state: {type: {nin: ["completed", "canceled"]}}}) { nodes { identifier title description url branchName state { name } } } } }`

// LinearIssues is the open issues assigned to the holder of the
// LINEAR_API_KEY in the environment, ErrNoLinear without one.
func LinearIssues(ctx context.Context) ([]Issue, error) {
	return linearIssues(ctx, LinearURL, os.Getenv("LINEAR_API_KEY"))
}

// linearIssues asks the GraphQL endpoint url with key. No error holds the
// key: Linear never echoes it, and the request's URL does not carry it.
func linearIssues(ctx context.Context, url, key string) ([]Issue, error) {
	if key == "" {
		return nil, ErrNoLinear
	}
	body, err := json.Marshal(map[string]string{"query": linearQuery})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", key) // a personal API key goes bare, as Linear's docs show
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		Data struct {
			Viewer struct {
				AssignedIssues struct {
					Nodes []struct {
						Identifier, Title, Description, URL, BranchName string
						State                                           struct{ Name string }
					}
				}
			}
		}
		Errors []struct {
			Message    string
			Extensions struct{ Code string }
		}
	}
	jerr := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&r)
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, ErrLinearAuth
	case len(r.Errors) > 0 && r.Errors[0].Extensions.Code == "AUTHENTICATION_ERROR":
		return nil, ErrLinearAuth
	case len(r.Errors) > 0:
		return nil, fmt.Errorf("Linear: %s", r.Errors[0].Message)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("Linear: %s", resp.Status)
	case jerr != nil:
		return nil, fmt.Errorf("Linear: %w", jerr)
	}
	var out []Issue
	for _, n := range r.Data.Viewer.AssignedIssues.Nodes {
		out = append(out, Issue{Key: n.Identifier, Title: n.Title, URL: n.URL, Body: n.Description, Branch: n.BranchName, State: n.State.Name})
	}
	return out, nil
}
