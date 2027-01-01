// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"log/slog"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// notifier sends notifications. The app works without them, so its errors are only logged,
// where Wails would not start.
type notifier struct {
	service *notifications.NotificationService
	problem error // it did not start
}

func newNotifier() *notifier { return &notifier{service: notifications.New()} }

func (n *notifier) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	if n.problem = n.service.ServiceStartup(ctx, options); n.problem != nil {
		slog.Warn("there will be no notifications", "error", n.problem)
	}
	return nil
}

func (n *notifier) ServiceShutdown() error {
	if n.problem != nil {
		return nil
	}
	return n.service.ServiceShutdown()
}

func (n *notifier) clicked(open func()) {
	n.service.OnNotificationResponse(func(notifications.NotificationResult) { open() })
}

// send shows a notification. The first time, macOS asks the person if it may.
func (n *notifier) send(text string) {
	if n.problem != nil {
		return
	}
	allowed, err := n.service.RequestNotificationAuthorization()
	if err == nil && allowed {
		// With the same ID, a new one takes the place of the last on a Mac.
		err = n.service.SendNotification(notifications.NotificationOptions{ID: "status", Title: "Rootcellar", Body: text})
	}
	if err != nil {
		slog.Warn("the notification was not shown", "error", err)
	}
}
