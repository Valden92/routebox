package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Valden92/routebox/internal/apps"
	"github.com/Valden92/routebox/internal/singbox"
)

// Optional read-only metadata. Failure must not hide the OS socket snapshot.
func observedConnectionDomains(ctx context.Context, controller *singbox.ClashController) ([]apps.ObservedConnection, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	body, err := controller.Connections(ctx)
	if err != nil {
		return nil, err
	}
	var data struct {
		Connections []struct {
			Metadata apps.ObservedConnection `json:"metadata"`
			ID       string                  `json:"id"`
			Upload   *uint64                 `json:"upload"`
			Download *uint64                 `json:"download"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, err
	}
	result := make([]apps.ObservedConnection, 0, len(data.Connections))
	sampledAt := time.Now().UnixMilli()
	for _, connection := range data.Connections {
		metadata := connection.Metadata
		if connection.Upload != nil && connection.Download != nil {
			metadata.Traffic = &apps.TrafficCounters{ID: connection.ID, Upload: *connection.Upload, Download: *connection.Download, SampledAt: sampledAt}
		}
		result = append(result, metadata)
	}
	return result, nil
}
