package restateobj

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// RestartUnfinished starts over the Steward and ItemLedger work an older build left half done.
// Restate resumes work by replaying its recorded steps, and refuses forever if the new code
// takes different steps. Call it before the new build accepts work, so nothing moves meanwhile.
// Finished steps of that work run again, which can repeat one model call.
func RestartUnfinished(ctx context.Context, adminURL string) (int, error) {
	var found struct {
		Rows []struct {
			ID string `json:"id"`
		} `json:"rows"`
	}
	err := adminCall(ctx, http.MethodPost, adminURL+"/query", map[string]string{"query": `SELECT id FROM sys_invocation
		WHERE target_service_name IN ('Steward', 'ItemLedger') AND journal_size > 1
		AND status NOT IN ('completed', 'scheduled', 'pending')`}, &found)
	if err != nil {
		return 0, err
	}
	for i, row := range found.Rows {
		for _, step := range []string{"kill", "restart-as-new"} {
			if err := adminCall(ctx, http.MethodPatch, adminURL+"/invocations/"+row.ID+"/"+step, nil, nil); err != nil {
				return i, err
			}
		}
	}
	return len(found.Rows), nil
}

func adminCall(ctx context.Context, method, url string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: %d %s", method, url, resp.StatusCode, raw)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}
