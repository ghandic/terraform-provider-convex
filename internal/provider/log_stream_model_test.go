package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/srs/terraform-provider-convex/internal/deployapi"
)

// logStreamCase is one sink type: what Convex returns for it, a stale state
// holding that sink, and what the model must hold after a read.
type logStreamCase struct {
	sink    string
	payload string
	// stale is state from an earlier apply: the same sink, older values, and
	// the credential configuration supplied.
	stale *logStreamModel
	// credential reads the sink's credential, which a read never changes.
	// Nil for sinks without one.
	credential func(*logStreamModel) types.String
	check      func(*testing.T, *logStreamModel)
}

func logStreamCases() []logStreamCase {
	topics := func(values ...string) types.List {
		list, _ := types.ListValueFrom(t0, types.StringType, values)
		return list
	}

	strMap := func(values map[string]string) types.Map {
		m, _ := types.MapValueFrom(t0, types.StringType, values)
		return m
	}

	nullList := types.ListNull(types.StringType)
	nullMap := types.MapNull(types.StringType)

	return []logStreamCase{
		{
			sink: "datadog",
			payload: `{"logStreamType":"datadog","id":"ls_dd","status":{"type":"active"},
				"siteLocation":"EU","ddTags":["team:core"],"service":"api","topics":["console"]}`,
			stale: &logStreamModel{Datadog: &datadogSinkModel{
				SiteLocation: types.StringValue("US1"),
				APIKey:       types.StringValue("dd-key"),
				Tags:         topics("team:old"),
				Service:      types.StringValue("old"),
				Topics:       nullList,
			}},
			credential: func(m *logStreamModel) types.String { return m.Datadog.APIKey },
			check: func(t *testing.T, m *logStreamModel) {
				d := m.Datadog
				wantString(t, "site_location", d.SiteLocation, "EU")
				wantString(t, "service", d.Service, "api")
				wantList(t, "tags", d.Tags, "team:core")
				wantList(t, "topics", d.Topics, "console")
			},
		},
		{
			sink: "webhook",
			payload: `{"logStreamType":"webhook","id":"ls_wh","status":{"type":"active"},
				"url":"https://example.com/hook","format":"jsonl","hmacSecret":"shh",
				"topics":["console","exception"]}`,
			stale: &logStreamModel{Webhook: &webhookSinkModel{
				URL:        types.StringValue("https://example.com/old"),
				Format:     types.StringValue("json"),
				Topics:     nullList,
				HMACSecret: types.StringValue("old"),
			}},
			check: func(t *testing.T, m *logStreamModel) {
				w := m.Webhook
				wantString(t, "url", w.URL, "https://example.com/hook")
				wantString(t, "format", w.Format, "jsonl")
				wantString(t, "hmac_secret", w.HMACSecret, "shh")
				wantList(t, "topics", w.Topics, "console", "exception")
			},
		},
		{
			sink: "axiom",
			payload: `{"logStreamType":"axiom","id":"ls_ax","status":{"type":"active"},
				"datasetName":"convex","attributes":[{"key":"env","value":"prod"}],
				"ingestUrl":"https://eu.axiom.co"}`,
			stale: &logStreamModel{Axiom: &axiomSinkModel{
				APIKey:      types.StringValue("ax-key"),
				DatasetName: types.StringValue("old"),
				Attributes:  nullMap,
				IngestURL:   types.StringNull(),
				Topics:      topics("console"),
			}},
			credential: func(m *logStreamModel) types.String { return m.Axiom.APIKey },
			check: func(t *testing.T, m *logStreamModel) {
				a := m.Axiom
				wantString(t, "dataset_name", a.DatasetName, "convex")
				wantString(t, "ingest_url", a.IngestURL, "https://eu.axiom.co")

				if !a.Attributes.Equal(strMap(map[string]string{"env": "prod"})) {
					t.Errorf("attributes = %v, want {env = prod}", a.Attributes)
				}

				// No topics means every topic, which state holds as null.
				if !a.Topics.IsNull() {
					t.Errorf("topics = %v, want null", a.Topics)
				}
			},
		},
		{
			sink:    "sentry",
			payload: `{"logStreamType":"sentry","id":"ls_se","status":{"type":"active"},"tags":{"env":"prod"}}`,
			stale: &logStreamModel{Sentry: &sentrySinkModel{
				DSN:  types.StringValue("https://key@sentry.io/1"),
				Tags: nullMap,
			}},
			credential: func(m *logStreamModel) types.String { return m.Sentry.DSN },
			check: func(t *testing.T, m *logStreamModel) {
				if !m.Sentry.Tags.Equal(strMap(map[string]string{"env": "prod"})) {
					t.Errorf("tags = %v, want {env = prod}", m.Sentry.Tags)
				}
			},
		},
		{
			sink: "posthog_logs",
			payload: `{"logStreamType":"postHogLogs","id":"ls_pl","status":{"type":"active"},
				"host":"https://eu.i.posthog.com","serviceName":"convex","topics":["console"]}`,
			stale: &logStreamModel{PostHogLogs: &posthogLogsModel{
				APIKey:      types.StringValue("phc_key"),
				Host:        types.StringNull(),
				ServiceName: types.StringValue("old"),
				Topics:      nullList,
			}},
			credential: func(m *logStreamModel) types.String { return m.PostHogLogs.APIKey },
			check: func(t *testing.T, m *logStreamModel) {
				p := m.PostHogLogs
				wantString(t, "host", p.Host, "https://eu.i.posthog.com")
				wantString(t, "service_name", p.ServiceName, "convex")
				wantList(t, "topics", p.Topics, "console")
			},
		},
		{
			sink: "posthog_error_tracking",
			payload: `{"logStreamType":"postHogErrorTracking","id":"ls_pe","status":{"type":"active"},
				"host":"https://eu.i.posthog.com"}`,
			stale: &logStreamModel{PostHogErrorTracking: &posthogErrorModel{
				APIKey: types.StringValue("phc_key"),
				Host:   types.StringNull(),
			}},
			credential: func(m *logStreamModel) types.String { return m.PostHogErrorTracking.APIKey },
			check: func(t *testing.T, m *logStreamModel) {
				wantString(t, "host", m.PostHogErrorTracking.Host, "https://eu.i.posthog.com")
			},
		},
	}
}

// t0 is a context for building fixtures outside a test.
var t0 = context.Background()

func TestLogStreamCasesCoverEverySink(t *testing.T) {
	covered := map[string]bool{}

	for _, c := range logStreamCases() {
		covered[c.sink] = true
	}

	for _, name := range sinkAttributeNames {
		if !covered[name] {
			t.Errorf("no log stream test case for sink %q", name)
		}
	}
}

// An import leaves state with no sink block, so the read that follows must
// build the block for whatever sink the remote stream is.
func TestLogStreamApplyAdoptsSinkAfterImport(t *testing.T) {
	for _, c := range logStreamCases() {
		t.Run(c.sink, func(t *testing.T) {
			stream := decodeStream(t, c.payload)
			m := importedModel(stream.ID)

			mustNoErrors(t, m.apply(t.Context(), stream))

			if got := sinkNames(m); got != c.sink {
				t.Fatalf("sink blocks after import = %q, want %q", got, c.sink)
			}

			c.check(t, m)

			if c.credential != nil && !c.credential(m).IsNull() {
				t.Errorf("credential = %v, want null after import", c.credential(m))
			}

			wantString(t, "status", m.Status, "active")

			// The adopted block must be writable to state as it is.
			var roundTrip logStreamModel
			state := stateOf(t, NewLogStreamResource(), m)
			mustNoErrors(t, state.Get(t.Context(), &roundTrip))

			if got := sinkNames(&roundTrip); got != c.sink {
				t.Errorf("sink blocks in written state = %q, want %q", got, c.sink)
			}
		})
	}
}

func TestLogStreamApplyUpdatesMatchingSink(t *testing.T) {
	for _, c := range logStreamCases() {
		t.Run(c.sink, func(t *testing.T) {
			stream := decodeStream(t, c.payload)
			m := c.stale
			m.DeploymentURL = types.StringValue("https://playful-otter-123.convex.cloud")
			m.ID = types.StringValue(stream.ID)

			var credential types.String
			if c.credential != nil {
				credential = c.credential(m)
			}

			mustNoErrors(t, m.apply(t.Context(), stream))

			if got := sinkNames(m); got != c.sink {
				t.Fatalf("sink blocks = %q, want %q", got, c.sink)
			}

			c.check(t, m)

			// The API never returns credentials, so a read keeps configuration's.
			if c.credential != nil && !c.credential(m).Equal(credential) {
				t.Errorf("credential = %v, want it kept as %v", c.credential(m), credential)
			}
		})
	}
}

// State naming one sink while the remote stream is another means the stream
// was replaced outside Terraform. That stays an error, and the read must not
// quietly swap the block.
func TestLogStreamApplyRejectsDifferentSink(t *testing.T) {
	cases := logStreamCases()

	for i, c := range cases {
		other := cases[(i+1)%len(cases)]

		t.Run(c.sink+" state, "+other.sink+" remote", func(t *testing.T) {
			stream := decodeStream(t, other.payload)
			m := c.stale

			diags := m.apply(t.Context(), stream)

			if !diags.HasError() {
				t.Fatal("apply() returned no error for a stream whose sink changed")
			}

			if summary := diags.Errors()[0].Summary(); summary != "Log stream sink changed outside Terraform" {
				t.Errorf("error summary = %q", summary)
			}

			if got := sinkNames(m); got != c.sink {
				t.Errorf("sink blocks = %q, want %q left as it was", got, c.sink)
			}
		})
	}
}

// The reported bug, end to end: terraform import, then the read Terraform
// runs straight after it, against a fake deployment.
func TestLogStreamImportThenRead(t *testing.T) {
	for _, c := range logStreamCases() {
		t.Run(c.sink, func(t *testing.T) {
			stream := decodeStream(t, c.payload)

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodGet || !strings.HasSuffix(req.URL.Path, "/get_log_stream/"+stream.ID) {
					http.Error(w, `{"code":"NotFound","message":"no such route"}`, http.StatusNotFound)
					return
				}

				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(c.payload))
			}))
			t.Cleanup(server.Close)

			r := &logStreamResource{token: "test-token"}

			imported := resource.ImportStateResponse{State: schemaOf(t, r)}
			r.ImportState(t.Context(), resource.ImportStateRequest{ID: server.URL + "/" + stream.ID}, &imported)
			mustNoErrors(t, imported.Diagnostics)

			read := resource.ReadResponse{State: imported.State}
			r.Read(t.Context(), resource.ReadRequest{State: imported.State}, &read)
			mustNoErrors(t, read.Diagnostics)

			var got logStreamModel
			mustNoErrors(t, read.State.Get(t.Context(), &got))

			if got.ID.ValueString() != stream.ID || got.DeploymentURL.ValueString() != server.URL {
				t.Errorf("id %v deployment_url %v, want %s and %s", got.ID, got.DeploymentURL, stream.ID, server.URL)
			}

			if names := sinkNames(&got); names != c.sink {
				t.Fatalf("sink blocks after import and read = %q, want %q", names, c.sink)
			}

			c.check(t, &got)
		})
	}
}

// importedModel is state as ImportState leaves it: the address and nothing else.
func importedModel(id string) *logStreamModel {
	return &logStreamModel{
		DeploymentURL: types.StringValue("https://playful-otter-123.convex.cloud"),
		ID:            types.StringValue(id),
		Status:        types.StringNull(),
		StatusReason:  types.StringNull(),
	}
}

func decodeStream(t *testing.T, payload string) *deployapi.LogStream {
	t.Helper()

	stream, err := deployapi.DecodeLogStream([]byte(payload))
	if err != nil {
		t.Fatalf("DecodeLogStream() error = %v", err)
	}

	return stream
}

func wantString(t *testing.T, name string, got types.String, want string) {
	t.Helper()

	if got.ValueString() != want || got.IsNull() {
		t.Errorf("%s = %v, want %q", name, got, want)
	}
}

func wantList(t *testing.T, name string, got types.List, want ...string) {
	t.Helper()

	var values []string
	mustNoErrors(t, got.ElementsAs(t0, &values, false))

	if got.IsNull() || strings.Join(values, ",") != strings.Join(want, ",") {
		t.Errorf("%s = %v, want %v", name, got, want)
	}
}
