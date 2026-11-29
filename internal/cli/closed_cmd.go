package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/DeliciousBuding/dida-cli/internal/webapi"
)

type closedListOptions struct {
	ProjectIDs      []string
	Statuses        []int
	From            string
	To              string
	CompletedUserID string
	Limit           int
}

func runClosed(args []string, jsonOut bool, stdout io.Writer, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		printClosedHelp(stdout)
		return 0
	}
	if args[0] != "list" {
		return fail("closed", fmt.Sprintf("unknown closed command %q", args[0]), jsonOut, stdout, stderr)
	}
	opts, err := parseClosedListFlags(args[1:], time.Now())
	if err != nil {
		return failTyped("closed list", "validation", err.Error(), "run: dida closed --help", jsonOut, stdout, stderr)
	}
	result, err := executeRead(func(ctx context.Context, client *webapi.Client) (any, error) {
		return client.ClosedItems(ctx, opts.ProjectIDs, opts.Statuses, opts.From, opts.To, opts.CompletedUserID)
	})
	if err != nil {
		return failTyped("closed list", "api", err.Error(), "", jsonOut, stdout, stderr)
	}
	items := result.([]map[string]any)
	total := len(items)
	items = limitMapItems(items, opts.Limit)
	data := map[string]any{
		"items":           items,
		"projectIds":      opts.ProjectIDs,
		"statuses":        opts.Statuses,
		"from":            opts.From,
		"to":              opts.To,
		"completedUserId": opts.CompletedUserID,
	}
	meta := map[string]any{"count": len(items), "total": total, "limit": opts.Limit}
	if jsonOut {
		return writeJSON(stdout, envelope{OK: true, Command: "closed list", Meta: meta, Data: data})
	}
	printMapList(stdout, items, "closed items")
	return 0
}

func parseClosedListFlags(args []string, now time.Time) (closedListOptions, error) {
	fromTime := startOfDay(now.AddDate(0, 0, -30))
	toTime := endOfDay(now)
	opts := closedListOptions{
		From:  fromTime.Format("2006-01-02 15:04:05"),
		To:    toTime.Format("2006-01-02 15:04:05"),
		Limit: 50,
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--project", "-p":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("%s requires a project id", args[i])
			}
			v, err := parseIDValue(args, i+1, "project")
			if err != nil {
				return opts, err
			}
			opts.ProjectIDs = append(opts.ProjectIDs, v)
			i++
		case "--status":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--status requires a value")
			}
			status, err := parseIntStrict(args[i+1])
			if err != nil || status < 0 {
				return opts, fmt.Errorf("--status must be a non-negative integer")
			}
			opts.Statuses = append(opts.Statuses, status)
			i++
		case "--from":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--from requires YYYY-MM-DD")
			}
			parsed, err := time.ParseInLocation("2006-01-02", args[i+1], now.Location())
			if err != nil {
				return opts, fmt.Errorf("--from must be YYYY-MM-DD")
			}
			fromTime = startOfDay(parsed)
			opts.From = fromTime.Format("2006-01-02 15:04:05")
			i++
		case "--to":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--to requires YYYY-MM-DD")
			}
			parsed, err := time.ParseInLocation("2006-01-02", args[i+1], now.Location())
			if err != nil {
				return opts, fmt.Errorf("--to must be YYYY-MM-DD")
			}
			toTime = endOfDay(parsed)
			opts.To = toTime.Format("2006-01-02 15:04:05")
			i++
		case "--completed-user":
			v, err := requireFlagValue(args, i+1, "--completed-user", "a user id")
			if err != nil {
				return opts, err
			}
			opts.CompletedUserID = v
			i++
		case "--limit":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("--limit requires a value")
			}
			parsed, err := parseIntStrict(args[i+1])
			if err != nil || parsed < 0 {
				return opts, fmt.Errorf("--limit must be a non-negative integer")
			}
			opts.Limit = parsed
			i++
		default:
			return opts, fmt.Errorf("unknown flag %q", args[i])
		}
	}
	if fromTime.After(toTime) {
		return opts, fmt.Errorf("--from must be before or equal to --to")
	}
	return opts, nil
}
