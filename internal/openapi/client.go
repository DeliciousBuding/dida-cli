package openapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type Client struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

func NewClient(token string) *Client {
	baseURL := os.Getenv("DIDA_OPENAPI_BASE_URL")
	if baseURL == "" {
		baseURL = DefaultAPIBaseURL
	}
	return &Client{
		BaseURL: baseURL,
		Token:   token,
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return fmt.Errorf("stopped after 10 redirects")
				}
				if len(via) > 0 {
					prev := via[len(via)-1].URL
					if (prev.Scheme == "https" && req.URL.Scheme != "https") || !strings.EqualFold(prev.Host, req.URL.Host) {
						req.Header.Del("Authorization")
						req.Header.Del("Cookie")
					}
				}
				return nil
			},
		},
	}
}

func (c *Client) Do(ctx context.Context, method string, path string, body io.Reader, out any) error {
	if strings.TrimSpace(c.Token) == "" {
		return fmt.Errorf("missing openapi access token")
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, body)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("openapi request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20)) // 16MB max
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("openapi returned HTTP %d: %s", resp.StatusCode, c.redactForError(string(data)))
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func (c *Client) Projects(ctx context.Context) ([]map[string]any, error) {
	var out []map[string]any
	if err := c.Do(ctx, http.MethodGet, "/project", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) Project(ctx context.Context, projectID string) (map[string]any, error) {
	var out map[string]any
	if err := c.Do(ctx, http.MethodGet, "/project/"+url.PathEscape(projectID), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) ProjectData(ctx context.Context, projectID string) (map[string]any, error) {
	var out map[string]any
	if err := c.Do(ctx, http.MethodGet, "/project/"+url.PathEscape(projectID)+"/data", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreateProject(ctx context.Context, payload map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPost, "/project", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) UpdateProject(ctx context.Context, projectID string, payload map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPost, "/project/"+url.PathEscape(projectID), payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) DeleteProject(ctx context.Context, projectID string) error {
	return c.Do(ctx, http.MethodDelete, "/project/"+url.PathEscape(projectID), nil, nil)
}

func (c *Client) Task(ctx context.Context, projectID string, taskID string) (map[string]any, error) {
	var out map[string]any
	path := "/project/" + url.PathEscape(projectID) + "/task/" + url.PathEscape(taskID)
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreateTask(ctx context.Context, payload map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPost, "/task", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) UpdateTask(ctx context.Context, taskID string, payload map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPost, "/task/"+url.PathEscape(taskID), payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CompleteTask(ctx context.Context, projectID string, taskID string) error {
	path := "/project/" + url.PathEscape(projectID) + "/task/" + url.PathEscape(taskID) + "/complete"
	return c.Do(ctx, http.MethodPost, path, nil, nil)
}

func (c *Client) DeleteTask(ctx context.Context, projectID string, taskID string) error {
	path := "/project/" + url.PathEscape(projectID) + "/task/" + url.PathEscape(taskID)
	return c.Do(ctx, http.MethodDelete, path, nil, nil)
}

func (c *Client) MoveTasks(ctx context.Context, payload any) (any, error) {
	var out any
	if err := c.doJSON(ctx, http.MethodPost, "/task/move", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CompletedTasks(ctx context.Context, payload map[string]any) ([]map[string]any, error) {
	var out []map[string]any
	if err := c.doJSON(ctx, http.MethodPost, "/task/completed", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) FilterTasks(ctx context.Context, payload map[string]any) ([]map[string]any, error) {
	var out []map[string]any
	if err := c.doJSON(ctx, http.MethodPost, "/task/filter", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) Focus(ctx context.Context, focusID string, focusType string) (map[string]any, error) {
	var out map[string]any
	path := "/focus/" + url.PathEscape(focusID) + "?type=" + url.QueryEscape(focusType)
	if err := c.Do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) Focuses(ctx context.Context, from string, to string, focusType string) ([]map[string]any, error) {
	var out []map[string]any
	values := url.Values{}
	values.Set("from", from)
	values.Set("to", to)
	values.Set("type", focusType)
	if err := c.Do(ctx, http.MethodGet, "/focus?"+values.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) DeleteFocus(ctx context.Context, focusID string, focusType string) (map[string]any, error) {
	var out map[string]any
	path := "/focus/" + url.PathEscape(focusID) + "?type=" + url.QueryEscape(focusType)
	if err := c.Do(ctx, http.MethodDelete, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) Habits(ctx context.Context) ([]map[string]any, error) {
	var out []map[string]any
	if err := c.Do(ctx, http.MethodGet, "/habit", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) Habit(ctx context.Context, habitID string) (map[string]any, error) {
	var out map[string]any
	if err := c.Do(ctx, http.MethodGet, "/habit/"+url.PathEscape(habitID), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) CreateHabit(ctx context.Context, payload map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPost, "/habit", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) UpdateHabit(ctx context.Context, habitID string, payload map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPost, "/habit/"+url.PathEscape(habitID), payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) UpsertHabitCheckin(ctx context.Context, habitID string, payload map[string]any) (map[string]any, error) {
	var out map[string]any
	if err := c.doJSON(ctx, http.MethodPost, "/habit/"+url.PathEscape(habitID)+"/checkin", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) HabitCheckins(ctx context.Context, habitIDs string, from string, to string) ([]map[string]any, error) {
	var out []map[string]any
	values := url.Values{}
	values.Set("habitIds", habitIDs)
	values.Set("from", from)
	values.Set("to", to)
	if err := c.Do(ctx, http.MethodGet, "/habit/checkins?"+values.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *Client) doJSON(ctx context.Context, method string, path string, payload any, out any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	return c.Do(ctx, method, path, bytes.NewReader(data), out)
}

func (c *Client) redactForError(value string) string {
	value = strings.TrimSpace(value)
	if c != nil && strings.TrimSpace(c.Token) != "" {
		value = strings.ReplaceAll(value, c.Token, "[REDACTED]")
		value = strings.ReplaceAll(value, "Bearer "+c.Token, "Bearer [REDACTED]")
	}
	if len(value) > 300 {
		return value[:300] + "..."
	}
	return value
}
