package seaweedfs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

func checkVolumeRegistration(ctx context.Context, client *http.Client, endpoint string, expected int32) error {
	if expected < 1 {
		return fmt.Errorf("expected at least one volume server")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("master topology returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var status struct {
		Topology struct {
			DataCenters []struct {
				Racks []struct {
					DataNodes []struct {
						URL string `json:"Url"`
					}
				}
			}
		}
	}
	if err := json.Unmarshal(body, &status); err != nil {
		return fmt.Errorf("invalid master topology: %w", err)
	}

	// A new server may have no volume IDs until the first allocation.
	servers := make(map[string]struct{})
	for _, dc := range status.Topology.DataCenters {
		for _, rack := range dc.Racks {
			for _, node := range rack.DataNodes {
				if address := strings.TrimSpace(node.URL); address != "" {
					servers[address] = struct{}{}
				}
			}
		}
	}
	if len(servers) < int(expected) {
		return fmt.Errorf("master has registered %d of %d volume servers", len(servers), expected)
	}
	return nil
}
