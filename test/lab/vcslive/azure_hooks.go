package vcslive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// AzureHookNotificationsFile holds each Azure DevOps service hook subscription
// that delivers to the scenario's listener or that the scenario's hooks root
// created, with its state and the notifications Azure DevOps recorded for it.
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

// azureHookType begins the Terraform type of every Azure DevOps service hook
// subscription a hooks root creates; Native.CreatedHooks entries of other
// types are not subscriptions and are not read.
const azureHookType = "azuredevops_servicehook_"

// azureNoNotification is LastResult for a subscription Azure DevOps recorded
// no notification for.
const azureNoNotification = "none"

// AzureHookNotificationsReport is AzureHookNotificationsFile's content. A
// listing that fails leaves Error, and the subscriptions the hooks root
// created are still read by their IDs.
type AzureHookNotificationsReport struct {
	ListenerURL   string                  `json:"listenerUrl"`
	Error         string                  `json:"error,omitempty"`
	Subscriptions []AzureHookSubscription `json:"subscriptions"`
}

// AzureHookSubscription is one service hook subscription with the repository
// and project it filters on. Address is the hooks root's Terraform address
// for a subscription it created, which names the event it was created for.
// Absent marks one the hooks root created that Azure DevOps answers 404 for:
// Azure DevOps no longer has it, so it delivers nothing and keeps no
// history. LastResult is the newest notification's result, "none" when Azure
// DevOps recorded none, and empty when the history was not read. A read that
// fails leaves Error, so one subscription's failure does not hide the others.
type AzureHookSubscription struct {
	ID              string                  `json:"id"`
	Address         string                  `json:"address,omitempty"`
	EventType       string                  `json:"eventType"`
	Status          string                  `json:"status"`
	ModifiedAt      string                  `json:"modifiedAt,omitempty"`
	ResourceVersion string                  `json:"resourceVersion"`
	Repository      string                  `json:"repository"`
	Project         string                  `json:"project"`
	Absent          bool                    `json:"absent,omitempty"`
	LastResult      string                  `json:"lastResult,omitempty"`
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

// azureSubscription is a subscription as Azure DevOps serves it, in its
// organization's listing and by its ID.
type azureSubscription struct {
	ID              string            `json:"id"`
	EventType       string            `json:"eventType"`
	Status          string            `json:"status"`
	ModifiedDate    string            `json:"modifiedDate"`
	ResourceVersion string            `json:"resourceVersion"`
	PublisherInputs map[string]string `json:"publisherInputs"`
	ConsumerInputs  map[string]string `json:"consumerInputs"`
}

// AzureHookNotifications reads the organization's service hook subscriptions
// whose URL is n.HookURL, and each subscription of n.CreatedHooks, and, for
// each, Azure DevOps's notification history. A created subscription the
// listing lacks is read by its ID, so one Azure DevOps deleted or moved to
// another URL is still reported. Each read has its own deadline, and a read
// that fails is recorded in the report, so the rest of it is still kept.
func (n *Native) AzureHookNotifications(ctx context.Context) *AzureHookNotificationsReport {
	report := &AzureHookNotificationsReport{ListenerURL: n.HookURL, Subscriptions: []AzureHookSubscription{}}
	created := map[string]string{}
	var order []string
	for _, hook := range n.CreatedHooks {
		if !strings.HasPrefix(hook.Address, azureHookType) {
			continue
		}
		if _, seen := created[hook.ID]; !seen {
			order = append(order, hook.ID)
		}
		created[hook.ID] = hook.Address
	}
	if n.HookURL == "" && len(order) == 0 {
		report.Error = "the scenario's listener URL is not named, so no subscription was matched"
		return report
	}
	var listing struct {
		Value []azureSubscription `json:"value"`
	}
	if err := n.azureRead(ctx, "/_apis/hooks/subscriptions?api-version=7.1", &listing); err != nil {
		report.Error = fmt.Sprintf("list service hook subscriptions: %v", err)
	}
	listed := map[string]bool{}
	for _, s := range listing.Value {
		address, mine := created[s.ID]
		if !mine && (n.HookURL == "" || s.ConsumerInputs["url"] != n.HookURL) {
			continue
		}
		listed[s.ID] = true
		report.Subscriptions = append(report.Subscriptions, n.azureHistory(ctx, s, address))
	}
	for _, id := range order {
		if listed[id] {
			continue
		}
		var s azureSubscription
		err := n.azureRead(ctx, "/_apis/hooks/subscriptions/"+url.PathEscape(id)+"?api-version=7.1", &s)
		switch {
		case errors.Is(err, errStatusNotFound):
			report.Subscriptions = append(report.Subscriptions, AzureHookSubscription{
				ID: id, Address: created[id], Absent: true, Notifications: []AzureHookNotification{},
			})
		case err != nil:
			report.Subscriptions = append(report.Subscriptions, AzureHookSubscription{
				ID: id, Address: created[id], Error: fmt.Sprintf("read subscription: %v", err), Notifications: []AzureHookNotification{},
			})
		default:
			s.ID = id
			report.Subscriptions = append(report.Subscriptions, n.azureHistory(ctx, s, created[id]))
		}
	}
	return report
}

// azureHistory is s as the report keeps it, with its notification history.
func (n *Native) azureHistory(ctx context.Context, s azureSubscription, address string) AzureHookSubscription {
	subscription := AzureHookSubscription{
		ID: s.ID, Address: address, EventType: s.EventType, Status: s.Status, ModifiedAt: s.ModifiedDate,
		ResourceVersion: s.ResourceVersion, Repository: s.PublisherInputs["repository"], Project: s.PublisherInputs["projectId"],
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
	path := "/_apis/hooks/subscriptions/" + url.PathEscape(s.ID) + "/notifications?" +
		url.Values{"api-version": {"7.1"}, "maxResults": {strconv.Itoa(azureNotificationsKept)}}.Encode()
	if err := n.azureRead(ctx, path, &history); err != nil {
		subscription.Error = fmt.Sprintf("read notifications: %v", err)
		return subscription
	}
	subscription.LastResult = azureNoNotification
	newest := 0
	for _, v := range history.Value {
		subscription.Notifications = append(subscription.Notifications, AzureHookNotification{
			ID: v.ID, CreatedAt: v.CreatedAt, ModifiedAt: v.ModifiedAt, EventType: v.Details.EventType,
			Status: v.Status, Result: v.Result, Attempts: v.Details.Attempts,
			Response:     cut(v.Details.Response, azureResponseBound),
			ErrorMessage: cut(v.Details.ErrorMessage, azureResponseBound),
			ErrorDetail:  cut(v.Details.ErrorDetail, azureResponseBound),
		})
		// Azure DevOps numbers a subscription's notifications upwards from 1.
		if v.ID > newest {
			newest, subscription.LastResult = v.ID, v.Result
		}
	}
	return subscription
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
