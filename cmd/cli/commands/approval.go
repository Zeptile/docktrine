package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

// How often to look whether a request was approved
var approvalPoll = 2 * time.Second

// waitForApproval says whether a request was refused until the key's owner
// approves it in the browser, and they now did: it goes through when it's
// sent again. Any other answer is left as it came.
func waitForApproval(resp *http.Response) (bool, error) {
	if resp.StatusCode != http.StatusForbidden {
		return false, nil
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return false, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	var refused struct {
		Approval *struct {
			ID        string    `json:"id"`
			URL       string    `json:"url"`
			ExpiresAt time.Time `json:"expires_at"`
			Why       string    `json:"why"`
		} `json:"approval"`
	}
	if json.Unmarshal(data, &refused) != nil || refused.Approval == nil || refused.Approval.ID == "" {
		return false, nil
	}
	a := refused.Approval
	// On stderr: the command's output may go to a script
	fmt.Fprintf(os.Stderr, "Waiting: %s. Approve it in your browser before %s:\n\n  %s\n\n(For CI, use an unattended key: docktrine keys unattended --help)\n",
		a.Why, a.ExpiresAt.Local().Format("15:04"), a.URL)

	// By this machine's clock, which may be off, only as a last resort
	deadline := time.Now().Add(15 * time.Minute)
	for time.Now().Before(deadline) {
		time.Sleep(approvalPoll)
		status, err := approvalStatus(a.ID)
		if err != nil {
			return false, err
		}
		switch status {
		case "approved":
			fmt.Fprintln(os.Stderr, "Approved.")
			return true, nil
		case "denied":
			return false, errors.New("denied: nothing was done")
		case "used":
			return false, errors.New("something else already used this approval: run the command again")
		case "expired":
			return false, errors.New("nobody approved it in time: nothing was done. Run the command again to ask again")
		}
	}
	return false, errors.New("gave up waiting for approval: nothing was done")
}

// approvalStatus is empty when the server couldn't be asked: it may be back
// in a moment.
func approvalStatus(id string) (string, error) {
	resp, err := sendRequest("GET", apiURL+"/approvals/"+url.PathEscape(id), nil)
	if err != nil {
		return "", nil
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		return "", nil
	}
	if err := handleError(resp); err != nil {
		return "", err
	}
	var a struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil {
		return "", nil
	}
	return a.Status, nil
}
