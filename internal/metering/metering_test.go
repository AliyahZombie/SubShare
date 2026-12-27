package metering

import (
	"errors"
	"strings"
	"testing"
)

func TestCumulativeReducer(t *testing.T) {
	r := Reducer{}
	events := []string{
		`{"response":{"modelVersion":"gemini-fixture","candidates":[{"content":{"parts":[{"text":"hello"},{"text":"思考","thought":true},{"functionCall":{"name":"tool","args":{"x":1}}}]}}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":4}}}`,
		`{"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":4}}`,
		`{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":110}}`,
	}
	for i, b := range events {
		if _, e := r.Observe(int64(i+1), []byte(b), false); e != nil {
			t.Fatal(e)
		}
	}
	p := r.Progress
	if *p.Usage.Input != 80 || *p.Usage.Cache != 20 || *p.Usage.Candidates != 8 || *p.Usage.Thoughts != 2 || *p.Usage.Output != 10 || !p.Usage.Final || p.Output.Unicode != 2 {
		t.Fatal(p)
	}
	before := p.Output
	if _, e := r.Observe(3, []byte(events[0]), false); e != nil || r.Progress.Output != before {
		t.Fatal("duplicate seq")
	}
	if _, e := r.Observe(5, []byte(`{}`), false); e == nil {
		t.Fatal("sequence gap")
	}
}

// H4 regression test: proto3 omits zero cachedContentTokenCount and
// thoughtsTokenCount. Uncached input MUST be billed as prompt - 0 = prompt.
func TestProto3OmittedCacheAndThoughtsDefaultToZero(t *testing.T) {
	r := Reducer{}
	p, e := r.Observe(1, []byte(`{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4835,"candidatesTokenCount":6,"totalTokenCount":4841}}`), false)
	if e != nil {
		t.Fatal(e)
	}
	if !p.Usage.Reliable() || !p.Usage.Final {
		t.Fatalf("expected reliable final usage, got %+v", p.Usage)
	}
	if p.Usage.Input == nil || *p.Usage.Input != 4835 {
		t.Fatalf("expected uncached input=4835, got %v", p.Usage.Input)
	}
	if p.Usage.Cache == nil || *p.Usage.Cache != 0 {
		t.Fatalf("expected cache=0, got %v", p.Usage.Cache)
	}
	if p.Usage.Candidates == nil || *p.Usage.Candidates != 6 || p.Usage.Thoughts == nil || *p.Usage.Thoughts != 0 || p.Usage.Output == nil || *p.Usage.Output != 6 {
		t.Fatalf("expected candidates=6 thoughts=0 output=6, got %+v", p.Usage)
	}
}

func TestMissingInvalidUsageAndMultimodalPassThrough(t *testing.T) {
	r := Reducer{}
	// Multimodal/tool parts in response must pass through without error.
	p, e := r.Observe(1, []byte(`{"candidates":[{"content":{"parts":[{"text":"only delta"},{"inlineData":{"mimeType":"image/png","data":"abc"}},{"executableCode":{"code":"1+1"}}]}}]} `), false)
	if e != nil || p.Usage.Reliable() || p.Usage.Output != nil {
		t.Fatal(p, e)
	}
	p, e = r.Observe(2, []byte(`{"usageMetadata":{"promptTokenCount":9}}`), false)
	if e != nil || p.Usage.Input == nil || *p.Usage.Input != 9 || *p.Usage.Cache != 0 || p.Usage.Candidates != nil || p.Usage.Output != nil || p.Final {
		t.Fatal(p, e)
	}
	for _, bad := range []string{
		`{"candidatesTokenCount":-1}`,
		`{"candidatesTokenCount":1.2}`,
		`{"promptTokenCount":1,"cachedContentTokenCount":2}`,
		`{"promptTokenCount":9223372036854775807,"candidatesTokenCount":1,"totalTokenCount":9223372036854775807}`,
		`{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":1}`,
	} {
		p, e = r.Observe(p.Seq+1, []byte(`{"usageMetadata":`+bad+`}`), false)
		if e != nil || !p.InvalidUsage || *p.Usage.Input != 9 {
			t.Fatal("invalid replaced reliable")
		}
	}
}

func TestSSEChunkAndBackpressure(t *testing.T) {
	raw := "data: " + strings.Repeat(" ", 20000) + "{}\n\ndata: [DONE]\n\n"
	count := 0
	e := SSE(strings.NewReader(raw), func(w, b []byte) error {
		count++
		if count == 1 && strings.TrimSpace(string(b)) != "{}" {
			t.Fatal("long line lost")
		}
		return nil
	})
	if e != nil || count != 2 {
		t.Fatal(e, count)
	}
	if e = SSE(strings.NewReader("data: {}"), func([]byte, []byte) error { t.Fatal("incomplete delivered"); return nil }); e == nil {
		t.Fatal("incomplete success")
	}
	err := errors.New("write failed")
	if e = SSE(strings.NewReader(raw), func([]byte, []byte) error { return err }); e != err {
		t.Fatal(e)
	}
}

func TestLocalInputEstimateSupportsMultimodalAndTools(t *testing.T) {
	c, e := Text("abcd中🙂")
	if e != nil || c.Tokens() != 3 {
		t.Fatal(c, e)
	}
	body := []byte(`{"model":"gemini-fixture","request":{"contents":[{"parts":[{"text":"hello中"},{"inlineData":{"mimeType":"image/png","data":"AAAA"}}]}],"tools":[{"googleSearch":{}},{"codeExecution":{}}]}}`)
	in, e := EstimateInput(body, nil, 65536, 1000000)
	if e != nil || in.Method != "local-bytes-v1" || in.Tokens < 1 || in.MaxOutput != DefaultPreholdOutput {
		t.Fatalf("unexpected local estimate: %+v err=%v", in, e)
	}
	clientMax := int64(512)
	in, e = EstimateInput(body, &clientMax, 65536, 1000000)
	if e != nil || in.MaxOutput != 512 {
		t.Fatalf("client maxOutput not honored: %+v err=%v", in, e)
	}
	// Context clamp prevents base64 payloads from overflowing pre-hold context.
	huge := make([]byte, 40000)
	in, e = EstimateInput(huge, nil, 1000, 500)
	if e != nil || in.Upper != 500 || in.MaxOutput != 1000 {
		t.Fatalf("expected context clamp: %+v err=%v", in, e)
	}
	// 50 MiB multimodal/base64 payload clamps cleanly and fast without over-holding.
	fiftyMiB := make([]byte, 50<<20)
	in, e = EstimateInput(fiftyMiB, nil, 65536, 1048576)
	if e != nil || in.Upper != 1048576 || in.MaxOutput != DefaultPreholdOutput {
		t.Fatalf("expected 50 MiB context clamp: %+v err=%v", in, e)
	}
}
