package vcslive

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// AzureHookNotificationsFile holds each Azure DevOps service hook subscription
// that delivers to the scenario's listener, with the notifications Azure
// DevOps recorded for it.
const AzureHookNotificationsFile = "azure-devops-hook-notifications.json"

// azureReadBound is each Azure DevOps read's own deadline; a variable so a
// test can shorten it.
var azureReadBound = 20 * time.Second

// azureNotificationsKept is the most notifications kept for one subscription,
// and azureResponseBound the most bytes kept of each text Azure DevOps recorded.
const (
	azureNotificationsKept = 100
	azureResponseBound     = 2000
)

// AzureHookNotificationsReport is AzureHookNotificationsFile's content. A
// listing that fails leaves Error and no subscriptions.
type AzureHookNotificationsReport struct {
	ListenerURL   string                  `json:"listenerUrl"`
	Error         string                  `json:"error,omitempty"`
	Subscriptions []AzureHookSubscription `json:"subscriptions"`
}

// AzureHookSubscription is one service hook subscription with the repository
// and project it filters on. A notification read that fails leaves Error, so
// one subscription's failure does not hide the others.
type AzureHookSubscription struct {
	ID              string                  `json:"id"`
	EventType       string                  `json:"eventType"`
	Status          string                  `json:"status"`
	ResourceVersion string                  `json:"resourceVersion"`
	Repository      string                  `json:"repository"`
	Project         string                  `json:"project"`
	Error           string                  `json:"error,omitempty"`
	Notifications   []AzureHookNotification `json:"notifications"`
}

// AzureHookNotification is Azure DevOps's record of one attempt to deliver an
// event. The event, the request and the subscription's consumer inputs, which
// carry the basic-auth secret, are not kept. Response is what the listener
// answered, and ErrorMessage and ErrorDetail are Azure DevOps's own account of
// a delivery that failed.
type AzureHookNotification struct {
	ID           int    `json:"id"`
	CreatedAt    string `json:"createdAt"`
	ModifiedAt   string `json:"modifiedAt"`
	EventType    string `json:"eventType"`
	Status       string `json:"status"`
	Result       string `json:"result"`
	Attempts     int    `json:"attempts"`
	Response     string `json:"response"`
	ErrorMessage string `json:"errorMessage,omitempty"`
	ErrorDetail  string `json:"errorDetail,omitempty"`
}

// AzureHookNotifications reads the organization's service hook subscriptions
// whose URL is n.HookURL and, for each, Azure DevOps's notification history.
// Each read has its own deadline, and a read that fails is recorded in the
// report, so the rest of it is still kept.
func (n *Native) AzureHookNotifications(ctx context.Context) *AzureHookNotificationsReport {
	report := &AzureHookNotificationsReport{ListenerURL: n.HookURL, Subscriptions: []AzureHookSubscription{}}
	if n.HookURL == "" {
		report.Error = "the scenario's listener URL is not named, so no subscription was matched"
		return report
	}
	var listing struct {
		Value []struct {
			ID              string            `json:"id"`
			EventType       string            `json:"eventType"`
			Status          string            `json:"status"`
			ResourceVersion string            `json:"resourceVersion"`
			PublisherInputs map[string]string `json:"publisherInputs"`
			ConsumerInputs  map[string]string `json:"consumerInputs"`
		} `json:"value"`
	}
	if err := n.azureRead(ctx, "/_apis/hooks/subscriptions?api-version=7.1", &listing); err != nil {
		report.Error = fmt.Sprintf("list service hook subscriptions: %v", err)
		return report
	}
	for _, listed := range listing.Value {
		if listed.ConsumerInputs["url"] != n.HookURL {
			continue
		}
		subscription := AzureHookSubscription{
			ID: listed.ID, EventType: listed.EventType, Status: listed.Status, ResourceVersion: listed.ResourceVersion,
			Repository: listed.PublisherInputs["repository"], Project: listed.PublisherInputs["projectId"],
			Notifications: []AzureHookNotification{},
		}
		var history struct {
			Value []struct {
				ID         int    `json:"id"`
				CreatedAt  string `json:"createdDate"`
				ModifiedAt string `json:"modifiedDate"`
				Status     string `json:"status"`
				Result     string `json:"result"`
				Details    struct {
					EventType    string `json:"eventType"`
					Attempts     int    `json:"requestAttempts"`
					Response     string `json:"response"`
					ErrorMessage string `json:"errorMessage"`
					ErrorDetail  string `json:"errorDetail"`
				} `json:"details"`
			} `json:"value"`
		}
		path := "/_apis/hooks/subscriptions/" + url.PathEscape(listed.ID) + "/notifications?" +
			url.Values{"api-version": {"7.1"}, "maxResults": {strconv.Itoa(azureNotificationsKept)}}.Encode()
		if err := n.azureRead(ctx, path, &history); err != nil {
			subscription.Error = fmt.Sprintf("read notifications: %v", err)
		}
		for _, v := range history.Value {
			subscription.Notifications = append(subscription.Notifications, AzureHookNotification{
				ID: v.ID, CreatedAt: v.CreatedAt, ModifiedAt: v.ModifiedAt, EventType: v.Details.EventType,
				Status: v.Status, Result: v.Result, Attempts: v.Details.Attempts,
				Response:     cut(v.Details.Response, azureResponseBound),
				ErrorMessage: cut(v.Details.ErrorMessage, azureResponseBound),
				ErrorDetail:  cut(v.Details.ErrorDetail, azureResponseBound),
			})
		}
		report.Subscriptions = append(report.Subscriptions, subscription)
	}
	return report
}

// azureRead runs one GET under its own deadline. The deadline derives from
// ctx without its cancellation or deadline, so a read that ran long, or a
// caller whose budget is spent, never shortens another read.
func (n *Native) azureRead(ctx context.Context, path string, out any) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), azureReadBound)
	defer cancel()
	return n.send(ctx, http.MethodGet, path, nil, out)
}

func cut(s string, limit int) string { return s[:min(len(s), limit)] }
