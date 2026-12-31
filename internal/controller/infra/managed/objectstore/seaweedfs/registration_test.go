package seaweedfs

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("SeaweedFS volume registration", func() {
	const single = `{"Topology":{"DataCenters":[{"Racks":[{"DataNodes":[{"Url":"volume-0:8444","VolumeIds":" 1-9"}]}]}]}}`
	const multiple = `{"Topology":{"DataCenters":[
		{"Racks":[{"DataNodes":[{"Url":"volume-0:8444"}]},{"DataNodes":[{"Url":"volume-1:8444"}]}]},
		{"Racks":[{"DataNodes":[{"Url":"volume-2:8444"}]}]}
	]}}`
	DescribeTable("waits for distinct servers registered with the master",
		func(status int, body string, expected int, wantErr string) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/dir/status" {
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(status)
				_, _ = io.WriteString(w, body)
			}))
			DeferCleanup(server.Close)

			err := checkVolumeRegistration(context.Background(), server.Client(), server.URL+"/dir/status", int32(expected))
			if wantErr == "" {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(MatchError(ContainSubstring(wantErr)))
			}
		},
		Entry("default layout", 200, single, 1, ""),
		Entry("new server before allocation", 200, `{"Topology":{"DataCenters":[{"Racks":[{"DataNodes":[{"Url":"volume-0:8444","VolumeIds":""}]}]}]}}`, 1, ""),
		Entry("racks and data centers", 200, multiple, 3, ""),
		Entry("one server hosts many volumes", 200, single, 2, "1 of 2"),
		Entry("master restarting", 200, `{"Topology":{"DataCenters":null}}`, 1, "0 of 1"),
		Entry("duplicate or missing addresses", 200, `{"Topology":{"DataCenters":[{"Racks":[{"DataNodes":[{"Url":"v:8444"},{"Url":"v:8444"},{}]}]}]}}`, 2, "1 of 2"),
		Entry("malformed topology", 200, `{"Topology":`, 1, "invalid master topology"),
		Entry("unsuccessful HTTP response", 503, single, 1, "HTTP 503"),
		Entry("no volume replicas", 200, single, 0, "at least one"),
	)
})
