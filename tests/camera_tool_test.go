package tests

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"mytoolcamera/internal/batch"
	"mytoolcamera/internal/export"
	"mytoolcamera/internal/httpauth"
	"mytoolcamera/internal/mockcam"
	"mytoolcamera/internal/model"
	"mytoolcamera/internal/netutil"
	"mytoolcamera/internal/protocol"
	"mytoolcamera/internal/scanner"
	"mytoolcamera/internal/server"
	"mytoolcamera/internal/storage"
)

func TestNetworkUtilities(t *testing.T) {
	if !netutil.IsValidIP("192.168.1.100") || netutil.IsValidIP("999.1.1.1") {
		t.Fatal("IsValidIP failed")
	}
	if got := netutil.Uint32ToIP(netutil.IPToUint32("192.168.1.10") + 5); got != "192.168.1.15" {
		t.Fatalf("expected 192.168.1.15, got %s", got)
	}
	if got := netutil.MaskToPrefix("255.255.255.0"); got != 24 {
		t.Fatalf("expected 24, got %d", got)
	}
	if got := netutil.PrefixToMask(24); got != "255.255.255.0" {
		t.Fatalf("expected 255.255.255.0, got %s", got)
	}
	if got := netutil.PrefixToMask(16); got != "255.255.0.0" {
		t.Fatalf("expected 255.255.0.0, got %s", got)
	}
	if got := netutil.PrefixToMask(0); got != "0.0.0.0" {
		t.Fatalf("expected 0.0.0.0 for /0, got %s", got)
	}
	if got := netutil.PrefixToMask(32); got != "255.255.255.255" {
		t.Fatalf("expected 255.255.255.255 for /32, got %s", got)
	}

	hosts := netutil.ExpandSubnetHosts("192.168.10.50", 24, 1024)
	if len(hosts) != 254 || hosts[0] != "192.168.10.1" || hosts[len(hosts)-1] != "192.168.10.254" {
		t.Fatalf("unexpected subnet hosts: len=%d", len(hosts))
	}
	if netutil.LookupOUIVendor("C0:56:E3:AA:BB:CC") != "Hikvision" {
		t.Fatal("expected Hikvision OUI")
	}
	if netutil.LookupOUIVendor("e0-ba-ad-11-22-33") != "Dahua" {
		t.Fatal("expected Dahua OUI")
	}
}

func TestHTTPDigestAuthMultiSchemeAndMaxBytes(t *testing.T) {
	ch := httpauth.ParseDigestChallenge([]string{`Digest realm="DS-2DE4225", nonce="abc123xyz", qop="auth", algorithm="MD5"`})
	if ch == nil || ch["realm"] != "DS-2DE4225" || ch["nonce"] != "abc123xyz" {
		t.Fatalf("failed parsing digest challenge: %+v", ch)
	}
	hdr := httpauth.BuildDigestHeader("PUT", "/ISAPI/PTZCtrl/channels/1/autoTrack", "admin", "password123", ch)
	if !strings.HasPrefix(hdr, `Digest username="admin"`) || !regexp.MustCompile(`response="[a-f0-9]{32}"`).MatchString(hdr) {
		t.Fatalf("invalid digest header: %s", hdr)
	}

	ch1 := httpauth.ParseDigestChallenge([]string{`Basic realm="cam", Digest realm="DS-2DE", nonce="n1", qop="auth", algorithm="MD5"`})
	if ch1 == nil || ch1["realm"] != "DS-2DE" || ch1["nonce"] != "n1" {
		t.Fatalf("multi-scheme Basic->Digest failed: %+v", ch1)
	}
	ch2 := httpauth.ParseDigestChallenge([]string{`Digest realm="DS-2DE", nonce="n2", Basic realm="other"`})
	if ch2 == nil || ch2["realm"] != "DS-2DE" || ch2["nonce"] != "n2" {
		t.Fatalf("multi-scheme Digest->Basic failed: %+v", ch2)
	}

	var seenAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/big" {
			_, _ = io.WriteString(w, strings.Repeat("A", 20000))
			return
		}
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Basic realm="fallback", Digest realm="TestRealm", nonce="abc999", qop="auth", algorithm="MD5"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, "Unauthorized")
			return
		}
		seenAuth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, "AUTHORIZED")
	}))
	defer ts.Close()

	res, err := httpauth.Request(context.Background(), ts.URL+"/protected", httpauth.RequestOptions{
		Method: "GET",
		Auth:   &model.Auth{Username: "admin", Password: "secret"},
	})
	if err != nil || res.StatusCode != 200 || res.Body != "AUTHORIZED" {
		t.Fatalf("digest retry failed: err=%v res=%+v", err, res)
	}
	if !strings.HasPrefix(seenAuth, `Digest username="admin", realm="TestRealm"`) {
		t.Fatalf("unexpected Authorization header: %s", seenAuth)
	}

	bigRes, err := httpauth.Request(context.Background(), ts.URL+"/big", httpauth.RequestOptions{
		Method:           "GET",
		MaxResponseBytes: 512,
	})
	if err != nil || !bigRes.Truncated || len(bigRes.Body) != 512 {
		t.Fatalf("expected truncated 512 bytes, got err=%v truncated=%v len=%d", err, bigRes.Truncated, len(bigRes.Body))
	}
}

func TestBatchIPPlanValidationAndConflictRejection(t *testing.T) {
	cams := []model.Camera{
		{ID: "c1", IP: "192.168.1.10", Name: "Cam 1"},
		{ID: "c2", IP: "192.168.1.11", Name: "Cam 2"},
		{ID: "c3", IP: "192.168.1.12", Name: "Cam 3"},
	}

	plan, err := batch.BuildBatchIPPlan(cams, model.BatchIPConfig{
		StartIP:      "10.10.20.100",
		PrefixLength: 24,
		Gateway:      "10.10.20.1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if plan[0].NewIP != "10.10.20.100" || plan[1].NewIP != "10.10.20.101" || plan[2].NewIP != "10.10.20.102" || plan[0].Conflict {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	if _, err := batch.BuildBatchIPPlan(cams, model.BatchIPConfig{StartIP: "invalid-ip"}); err == nil {
		t.Fatal("expected error for invalid start IP")
	}
	if _, err := batch.BuildBatchIPPlan(cams[:1], model.BatchIPConfig{StartIP: "10.0.0.10", DNS2: "bad-dns"}); err == nil || !strings.Contains(err.Error(), "DNS 2") {
		t.Fatalf("expected DNS 2 error, got %v", err)
	}

	dupCams := []model.Camera{
		{ID: "d1", IP: "192.168.1.64"},
		{ID: "d2", IP: "192.168.2.64"},
	}
	_, err = batch.ApplyBatchIP(context.Background(), dupCams, model.BatchIPConfig{
		Mode:          "preserve_octet",
		TargetPrefix3: "192.168.10",
		Gateway:       "192.168.10.1",
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "trùng địa chỉ IP đích") {
		t.Fatalf("expected duplicate IP conflict error, got %v", err)
	}
}

func TestEndToEndMockCameraFarm(t *testing.T) {
	farm := &mockcam.Farm{}
	cams, err := farm.Start()
	if err != nil {
		t.Fatalf("failed starting mock farm: %v", err)
	}
	defer farm.Stop()

	ctx := context.Background()
	auth := &model.Auth{Username: "admin", Password: "123"}

	// 1. Batch Tracking ON
	onRes := batch.ApplyBatchTracking(ctx, cams, true, auth)
	for _, r := range onRes {
		if !r.Success || r.Enabled == nil || !*r.Enabled {
			t.Fatalf("expected tracking ON success, got %+v", r)
		}
	}
	for _, c := range farm.Cameras {
		if !c.GetTracking() {
			t.Fatalf("mock camera %s did not enable tracking", c.Brand)
		}
	}

	// 2. Batch Tracking OFF
	offRes := batch.ApplyBatchTracking(ctx, cams, false, auth)
	for _, r := range offRes {
		if !r.Success || r.Enabled == nil || *r.Enabled {
			t.Fatalf("expected tracking OFF success, got %+v", r)
		}
	}

	// 3. Batch IP Change
	ipRes, err := batch.ApplyBatchIP(ctx, cams, model.BatchIPConfig{
		StartIP:      "172.16.50.10",
		PrefixLength: 24,
		Gateway:      "172.16.50.1",
		DHCP:         false,
	}, auth)
	if err != nil {
		t.Fatalf("batch IP failed: %v", err)
	}
	for i, r := range ipRes {
		if !r.Success {
			t.Fatalf("camera %d IP change failed: %+v", i, r)
		}
	}
	expectedIPs := []string{"172.16.50.10", "172.16.50.11", "172.16.50.12", "172.16.50.13"}
	for i, exp := range expectedIPs {
		if got := farm.Cameras[i].GetIP(); got != exp {
			t.Fatalf("cam %d expected IP %s, got %s", i, exp, got)
		}
	}

	// 4. Gateway, Tracking status, Password, Time, Video, OSD
	gwRes, err := batch.ApplyBatchGateway(ctx, cams, "172.16.50.254", auth)
	if err != nil || len(gwRes) != 4 {
		t.Fatalf("batch gateway failed: err=%v len=%d", err, len(gwRes))
	}
	for _, r := range gwRes {
		if !r.Success {
			t.Fatalf("gateway failed: %+v", r)
		}
	}

	trkSt := batch.ApplyBatchTrackingStatus(ctx, cams, auth)
	if !trkSt[0].Supported || trkSt[0].State != "disabled" {
		t.Fatalf("unexpected Hikvision tracking status: %+v", trkSt[0])
	}
	if !trkSt[1].Supported || trkSt[1].State != "disabled" {
		t.Fatalf("unexpected Dahua tracking status: %+v", trkSt[1])
	}

	var hikAndDahua []model.Camera
	for _, c := range cams {
		if c.DetectedProtocol != "onvif" {
			hikAndDahua = append(hikAndDahua, c)
		}
	}
	pwRes, err := batch.ApplyBatchPassword(ctx, hikAndDahua, model.PasswordConfig{NewPassword: "NewPass@123"}, auth)
	if err != nil {
		t.Fatalf("batch password failed: %v", err)
	}
	for _, r := range pwRes {
		if !r.Success {
			t.Fatalf("password failed: %+v", r)
		}
	}
	for _, r := range batch.ApplyBatchTimeSync(ctx, hikAndDahua, model.TimeSyncConfig{GMTOffset: model.IntPtr(7)}, auth) {
		if !r.Success {
			t.Fatalf("time sync failed: %+v", r)
		}
	}
	for _, r := range batch.ApplyBatchVideo(ctx, hikAndDahua, model.VideoConfig{MainFPS: 25, MainBitrate: 2048, MainIframe: 50, BitrateType: "VBR", SubFPS: 15, SubBitrate: 768}, auth) {
		if !r.Success {
			t.Fatalf("video config failed: %+v", r)
		}
	}
	for _, r := range batch.ApplyBatchOsd(ctx, hikAndDahua, model.OsdConfig{EnableDisplay: model.BoolPtr(true)}, auth) {
		if !r.Success {
			t.Fatalf("osd config failed: %+v", r)
		}
	}
}

func TestSadpParserAndXMLEscaping(t *testing.T) {
	sampleXML := `<?xml version="1.0" encoding="UTF-8"?>
  <ProbeMatch>
    <Uuid>1234-ABCD</Uuid>
    <Types>inquiry</Types>
    <DeviceType>11234</DeviceType>
    <DeviceDescription>DS-2CD2143G2-I</DeviceDescription>
    <DeviceSN>DS-2CD2143G2-I20230101AAWR123456789</DeviceSN>
    <CommandPort>8000</CommandPort>
    <HttpPort>80</HttpPort>
    <MAC>c0-56-e3-11-22-33</MAC>
    <IPv4Address>192.0.0.64</IPv4Address>
    <IPv4SubnetMask>255.255.255.0</IPv4SubnetMask>
    <IPv4Gateway>192.0.0.1</IPv4Gateway>
    <DHCP>false</DHCP>
    <Activated>true</Activated>
  </ProbeMatch>`

	cam := protocol.ParseSadpMatch(sampleXML)
	if cam == nil || cam.IP != "192.0.0.64" || cam.MAC != "C0:56:E3:11:22:33" || cam.Model != "DS-2CD2143G2-I" || !cam.SadpSupported {
		t.Fatalf("unexpected SADP parsed cam: %+v", cam)
	}

	sadpXML := protocol.BuildSadpUpdateXML(protocol.SadpUpdateParams{
		UUID: "U1", MACHyphen: "AA-BB-CC-DD-EE-FF", Password: `P&ss<1>"'`,
		IP: "192.168.1.50", SubnetMask: "255.255.255.0", Gateway: "192.168.1.1",
	})
	if !strings.Contains(sadpXML, `<Password>P&amp;ss&lt;1&gt;&quot;&apos;</Password>`) {
		t.Fatalf("SADP XML not escaped: %s", sadpXML)
	}
}

func TestOnvifScopesAndNonOnvifHTMLRejection(t *testing.T) {
	scopes := protocol.ParseScopes("onvif://www.onvif.org/name/Cam%ZZ100% onvif://www.onvif.org/hardware/Model%20A")
	if scopes.Name != "Cam%ZZ100%" || scopes.Hardware != "Model A" {
		t.Fatalf("unexpected scopes: %+v", scopes)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html><body>Router login</body></html>")
	}))
	defer ts.Close()
	port := ts.Listener.Addr().(*net.TCPAddr).Port

	cam := &model.Camera{
		ID: "127.0.0.1", IP: "127.0.0.1", Port: port, HTTPPort: port,
		FirmwareVersion: "V5.7.0", SerialNumber: "SADP-SN-01",
		OnvifSupported: model.BoolPtr(false),
	}
	scanner.EnrichCamera(context.Background(), cam, nil)
	if cam.OnvifSupported != nil && *cam.OnvifSupported {
		t.Fatal("HTML 200 should not mark onvifSupported=true")
	}
	if cam.CameraType != "unknown" || cam.FirmwareVersion != "V5.7.0" || cam.SerialNumber != "SADP-SN-01" {
		t.Fatalf("enrichCamera corrupted metadata: %+v", cam)
	}
}

func TestTrackingFixedUnknownAndDiagnostics(t *testing.T) {
	ctx := context.Background()
	auth := &model.Auth{Username: "admin", Password: "123"}

	fixed := model.Camera{ID: "f1", IP: "192.168.1.20", Port: 80, CameraType: "fixed"}
	st := batch.ApplyBatchTrackingStatus(ctx, []model.Camera{fixed}, auth)
	if st[0].Supported || st[0].State != "not_applicable" {
		t.Fatalf("unexpected fixed status: %+v", st[0])
	}
	tog := batch.ApplyBatchTracking(ctx, []model.Camera{fixed}, true, auth)
	if tog[0].Success {
		t.Fatal("fixed camera must not toggle tracking")
	}

	unk := model.Camera{ID: "u1", IP: "127.0.0.1", Port: 1, CameraType: "unknown", OnvifSupported: model.BoolPtr(false)}
	ust := batch.ApplyBatchTrackingStatus(ctx, []model.Camera{unk}, auth)
	if ust[0].State != "unknown" || !strings.Contains(ust[0].Reason, "Chưa xác nhận được camera") {
		t.Fatalf("unexpected unknown status: %+v", ust[0])
	}

	// Hikvision deviceInfo diagnostics on 404 tracking endpoint
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ISAPI/System/deviceInfo" {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, `<DeviceInfo><manufacturer>Hikvision</manufacturer><model>DS-2DE_TEST</model><firmwareVersion>V5.8</firmwareVersion><serialNumber>TEST-123</serialNumber></DeviceInfo>`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()
	port := ts.Listener.Addr().(*net.TCPAddr).Port

	hik := model.Camera{ID: "h1", IP: "127.0.0.1", Port: port, Brand: "Hikvision", CameraType: "ptz"}
	hst := batch.ApplyBatchTrackingStatus(ctx, []model.Camera{hik}, auth)
	if hst[0].State != "unsupported" || hst[0].DeviceInfo == nil || hst[0].DeviceInfo.Model != "DS-2DE_TEST" || !strings.Contains(hst[0].Reason, "DS-2DE_TEST / V5.8") {
		t.Fatalf("unexpected hik diagnostics: %+v", hst[0])
	}

	// Unrecognized HTML deviceInfo
	tsHTML := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ISAPI/System/deviceInfo" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html><title>Web</title></html>`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer tsHTML.Close()
	hikHTML := model.Camera{ID: "h2", IP: "127.0.0.1", Port: tsHTML.Listener.Addr().(*net.TCPAddr).Port, Brand: "Hikvision", CameraType: "ptz"}
	hst2 := batch.ApplyBatchTrackingStatus(ctx, []model.Camera{hikHTML}, auth)
	if !strings.Contains(hst2[0].Reason, "HTTP 200 nhưng nội dung không có định dạng thông tin Hikvision") {
		t.Fatalf("expected unrecognized deviceInfo diagnostic, got %+v", hst2[0])
	}
}

func TestDahuaBracketsOKCheckVideoGatewayAndTimeSync(t *testing.T) {
	if !protocol.IsDahuaOK("OK\r\n") || !protocol.IsDahuaOK("OK") || protocol.IsDahuaOK("Token invalid") || protocol.IsDahuaOK("broken") {
		t.Fatal("IsDahuaOK check failed")
	}
	q := protocol.BuildDahuaQuery([][2]string{
		{"Encode[0].MainFormat[0].Video.FPS", "25"},
		{"VideoWidget[0].ChannelTitle.Name", "A & B"},
	})
	if q != "Encode[0].MainFormat[0].Video.FPS=25&VideoWidget[0].ChannelTitle.Name=A%20%26%20B" {
		t.Fatalf("unexpected Dahua query: %s", q)
	}

	type capturedReq struct {
		method string
		url    string
		body   string
	}
	var mu sync.Mutex
	var reqs []capturedReq

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		reqs = append(reqs, capturedReq{method: r.Method, url: r.URL.RequestURI(), body: string(b)})
		mu.Unlock()

		if r.URL.Path == "/ISAPI/Security/users" && r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `<UserList><User><id>2</id><userName>operator</userName><userLevel>Operator</userLevel></User></UserList>`)
			return
		}
		if r.URL.Path == "/ISAPI/System/Network/interfaces/1" && r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `<NetworkInterface><IPAddress><ipAddress>10.0.0.5</ipAddress><subnetMask>255.255.0.0</subnetMask><DefaultGateway><ipAddress>10.0.0.1</ipAddress></DefaultGateway><PrimaryDNS><ipAddress>1.1.1.1</ipAddress></PrimaryDNS></IPAddress></NetworkInterface>`)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/ISAPI/PTZCtrl/channels/1/autoTrack") {
			_, _ = io.WriteString(w, `<ns:autoTrack><ns:enabled>true</ns:enabled></ns:autoTrack>`)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/cgi-bin/") {
			_, _ = io.WriteString(w, "OK\r\n")
			return
		}
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `<ResponseStatus><statusCode>1</statusCode></ResponseStatus>`)
	}))
	defer ts.Close()
	port := ts.Listener.Addr().(*net.TCPAddr).Port
	ctx := context.Background()

	hikCam := model.Camera{ID: "h1", IP: "127.0.0.1", Port: port, Brand: "Hikvision", OnvifSupported: model.BoolPtr(false), CameraType: "ptz"}
	dahuaCam := model.Camera{ID: "d1", IP: "127.0.0.1", Port: port, Brand: "Dahua", OnvifSupported: model.BoolPtr(false)}

	// Password user lookup + XML escape
	if _, err := protocol.SetCameraPassword(ctx, hikCam, &model.Auth{Username: "operator", Password: "old"}, "A&B<C>"); err != nil {
		t.Fatalf("password failed: %v", err)
	}
	// OSD XML escape
	if _, err := protocol.SetCameraOsd(ctx, hikCam, &model.Auth{Username: "admin", Password: "old"}, "Kho A & B <1>", true); err != nil {
		t.Fatalf("osd failed: %v", err)
	}
	// Full video config on both brands
	vcfg := model.VideoConfig{
		MainFPS: 25, MainBitrate: 2048, MainIframe: 50, BitrateType: "CBR",
		SubFPS: 15, SubBitrate: 512, SubIframe: 30, SubCodec: "H.265",
		ChangeIframe: true, DisableDynAnalysis: true, DisableMotionEvent: true,
	}
	if _, err := protocol.SetCameraVideoConfig(ctx, dahuaCam, &model.Auth{Username: "admin", Password: "123"}, vcfg); err != nil {
		t.Fatalf("dahua video failed: %v", err)
	}
	if _, err := protocol.SetCameraVideoConfig(ctx, hikCam, &model.Auth{Username: "admin", Password: "123"}, vcfg); err != nil {
		t.Fatalf("hik video failed: %v", err)
	}
	// Gateway-only preserving IP/mask/DNS
	gwRes, err := batch.ApplyBatchGateway(ctx, []model.Camera{hikCam, dahuaCam}, "10.0.0.254", &model.Auth{Username: "admin", Password: "123"})
	if err != nil || !gwRes[0].Success || !gwRes[1].Success {
		t.Fatalf("gateway-only failed: err=%v res=%+v", err, gwRes)
	}
	// Time sync GMT+0 and GMT-5
	t0 := batch.ApplyBatchTimeSync(ctx, []model.Camera{hikCam}, model.TimeSyncConfig{GMTOffset: model.IntPtr(0)}, &model.Auth{Username: "admin", Password: "123"})
	tNeg := batch.ApplyBatchTimeSync(ctx, []model.Camera{hikCam}, model.TimeSyncConfig{GMTOffset: model.IntPtr(-5)}, &model.Auth{Username: "admin", Password: "123"})
	if !strings.Contains(t0[0].Message, "GMT+0") || !strings.Contains(tNeg[0].Message, "GMT-5") {
		t.Fatalf("unexpected time sync messages: %+v %+v", t0[0], tNeg[0])
	}
	// Namespaced <ns:enabled>
	nst := batch.ApplyBatchTrackingStatus(ctx, []model.Camera{hikCam}, &model.Auth{Username: "admin", Password: "123"})
	if !nst[0].Supported || nst[0].Enabled == nil || !*nst[0].Enabled {
		t.Fatalf("expected namespaced tracking enabled=true, got %+v", nst[0])
	}

	mu.Lock()
	defer mu.Unlock()
	foundUser2, foundOsdEsc, foundDahuaVid, foundHik102, foundHikMd, foundHikGwPreserved, foundDahuaGw, foundTZ0, foundTZNeg := false, false, false, false, false, false, false, false, false
	for _, r := range reqs {
		if r.method == "PUT" && r.url == "/ISAPI/Security/users/2" && strings.Contains(r.body, "<password>A&amp;B&lt;C&gt;</password>") {
			foundUser2 = true
		}
		if r.method == "PUT" && r.url == "/ISAPI/System/Video/inputs/channels/1/overlays" && strings.Contains(r.body, "<channelName>Kho A &amp; B &lt;1&gt;</channelName>") {
			foundOsdEsc = true
		}
		if strings.Contains(r.url, "Encode[0].ExtraFormat[0].Video.Compression=H.265") && strings.Contains(r.url, "MotionDetect[0].Enable=false") && strings.Contains(r.url, "VideoAnalyseGlobal[0].Enable=false") {
			foundDahuaVid = true
		}
		if r.method == "PUT" && r.url == "/ISAPI/Streaming/channels/102" && strings.Contains(r.body, "<videoCodecType>H.265</videoCodecType>") {
			foundHik102 = true
		}
		if r.method == "PUT" && r.url == "/ISAPI/System/Video/inputs/channels/1/motionDetection" && strings.Contains(r.body, "<enableHighlight>false</enableHighlight>") {
			foundHikMd = true
		}
		if r.method == "PUT" && r.url == "/ISAPI/System/Network/interfaces/1" && strings.Contains(r.body, "<subnetMask>255.255.0.0</subnetMask>") && strings.Contains(r.body, "<DefaultGateway><ipAddress>10.0.0.254</ipAddress></DefaultGateway>") {
			foundHikGwPreserved = true
		}
		if r.url == "/cgi-bin/configManager.cgi?action=setConfig&Network.eth0.DefaultGateway=10.0.0.254" {
			foundDahuaGw = true
		}
		if r.url == "/ISAPI/System/time" && strings.Contains(r.body, "<timeZone>CST-00:00:00</timeZone>") {
			foundTZ0 = true
		}
		if r.url == "/ISAPI/System/time" && strings.Contains(r.body, "<timeZone>CST+05:00:00</timeZone>") {
			foundTZNeg = true
		}
	}
	if !foundUser2 || !foundOsdEsc || !foundDahuaVid || !foundHik102 || !foundHikMd || !foundHikGwPreserved || !foundDahuaGw || !foundTZ0 || !foundTZNeg {
		t.Fatalf("missing expected protocol calls: user2=%v osd=%v dVid=%v h102=%v hMd=%v hGw=%v dGw=%v tz0=%v tzNeg=%v",
			foundUser2, foundOsdEsc, foundDahuaVid, foundHik102, foundHikMd, foundHikGwPreserved, foundDahuaGw, foundTZ0, foundTZNeg)
	}
}

func TestResolveHTTPPort(t *testing.T) {
	if scanner.ResolveHTTPPort([]int{8000, 554}, 80) != 80 {
		t.Fatal("must not infer proprietary port 8000")
	}
	if scanner.ResolveHTTPPort([]int{8000, 8080}, 80) != 8080 {
		t.Fatal("expected 8080")
	}
	if scanner.ResolveHTTPPort([]int{8000, 8080}, 8000) != 8000 {
		t.Fatal("expected requested override 8000")
	}
}

func TestServerSecurityAndStaticEndpoints(t *testing.T) {
	publicDir := filepath.Join("..", "public")
	var boundPort int
	app := server.New(os.DirFS(publicDir), func() int { return boundPort })
	ts := httptest.NewServer(app)
	defer ts.Close()
	boundPort = ts.Listener.Addr().(*net.TCPAddr).Port

	// Favicon
	favRes, err := http.Get(ts.URL + "/favicon.svg")
	if err != nil || favRes.StatusCode != 200 || !strings.Contains(favRes.Header.Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("favicon failed: err=%v res=%+v", err, favRes)
	}
	_ = favRes.Body.Close()

	// Demo endpoint does not exist
	demoRes, err := http.Post(ts.URL+"/api/demo/start", "application/json", bytes.NewBufferString("{}"))
	if err != nil || demoRes.StatusCode != 404 {
		t.Fatalf("expected 404 for /api/demo/start, got err=%v status=%d", err, demoRes.StatusCode)
	}
	_ = demoRes.Body.Close()

	// Cross-origin CSRF blocked
	csrfReq, _ := http.NewRequest("POST", ts.URL+"/api/batch/ip/preview", bytes.NewBufferString("{}"))
	csrfReq.Header.Set("Origin", "https://evil.example")
	csrfReq.Header.Set("Content-Type", "application/json")
	csrfRes, err := http.DefaultClient.Do(csrfReq)
	if err != nil || csrfRes.StatusCode != 403 {
		t.Fatalf("expected 403 CSRF, got err=%v status=%d", err, csrfRes.StatusCode)
	}
	_ = csrfRes.Body.Close()

	// Non-JSON Content-Type rejected with 415
	ctRes, err := http.Post(ts.URL+"/api/batch/ip/preview", "text/plain", bytes.NewBufferString("{}"))
	if err != nil || ctRes.StatusCode != 415 {
		t.Fatalf("expected 415, got err=%v status=%d", err, ctRes.StatusCode)
	}
	_ = ctRes.Body.Close()

	// Invalid JSON rejected with 400
	badJSONRes, err := http.Post(ts.URL+"/api/batch/ip/preview", "application/json", bytes.NewBufferString("{not-json"))
	if err != nil || badJSONRes.StatusCode != 400 {
		t.Fatalf("expected 400, got err=%v status=%d", err, badJSONRes.StatusCode)
	}
	_ = badJSONRes.Body.Close()

	// Path traversal blocked with 403
	travRes, err := http.Get(ts.URL + "/%2e%2e/go.mod")
	if err != nil || travRes.StatusCode != 403 {
		t.Fatalf("expected 403 traversal, got err=%v status=%d", err, travRes.StatusCode)
	}
	_ = travRes.Body.Close()

	// Valid same-origin request succeeds
	okReq, _ := http.NewRequest("POST", ts.URL+"/api/batch/ip/preview", bytes.NewBufferString(`{"cameras":[{"id":"c1","ip":"192.168.1.10"}],"config":{"startIp":"10.0.0.10","prefixLength":24}}`))
	okReq.Header.Set("Origin", ts.URL)
	okReq.Header.Set("Content-Type", "application/json")
	okRes, err := http.DefaultClient.Do(okReq)
	if err != nil || okRes.StatusCode != 200 {
		t.Fatalf("expected 200, got err=%v status=%d", err, okRes.StatusCode)
	}
	defer okRes.Body.Close()
	var parsed struct {
		Plan []model.BatchIPPlanItem `json:"plan"`
	}
	if err := json.NewDecoder(okRes.Body).Decode(&parsed); err != nil || len(parsed.Plan) != 1 || parsed.Plan[0].NewIP != "10.0.0.10" {
		t.Fatalf("unexpected preview plan: %+v err=%v", parsed, err)
	}
}

func TestExtendedFeaturesOnMockFarm(t *testing.T) {
	farm := &mockcam.Farm{}
	cams, err := farm.Start()
	if err != nil {
		t.Fatalf("failed starting mock farm: %v", err)
	}
	defer farm.Stop()

	ctx := context.Background()
	auth := &model.Auth{Username: "admin", Password: "123"}

	// 1. Batch Ping (4 online + 1 offline closed port)
	pingList := append(append([]model.Camera{}, cams...), model.Camera{ID: "off-1", IP: "127.0.0.1", Port: 1, HTTPPort: 1})
	pingRes := batch.ApplyBatchPing(ctx, pingList)
	for i := 0; i < 4; i++ {
		if !pingRes[i].Online || pingRes[i].LatencyMs < 1 {
			t.Fatalf("expected mock cam %d online, got %+v", i, pingRes[i])
		}
	}
	if pingRes[4].Online {
		t.Fatalf("expected closed port camera offline, got %+v", pingRes[4])
	}

	// 2. Batch Reboot across Hikvision, Dahua, Uniview ONVIF, KBVision
	rebootRes := batch.ApplyBatchReboot(ctx, cams, auth)
	for _, r := range rebootRes {
		if !r.Success {
			t.Fatalf("reboot failed: %+v", r)
		}
	}

	// 3. Snapshot Preview JPEG bytes
	for _, idx := range []int{0, 1} {
		data, ct, err := batch.GetCameraSnapshot(ctx, cams[idx], auth)
		if err != nil || !strings.HasPrefix(ct, "image/") || len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
			t.Fatalf("snapshot failed for cam %d: err=%v ct=%s len=%d", idx, err, ct, len(data))
		}
	}

	// 4. SADP Activate XML escaping + Batch Activate
	actXML := protocol.BuildSadpActivateXML("U1", "C0-56-E3-01-02-03", "Act&Pass<1>")
	if !strings.Contains(actXML, "<Types>activate</Types>") || !strings.Contains(actXML, "<Password>Act&amp;Pass&lt;1&gt;</Password>") {
		t.Fatalf("unexpected SADP activate XML: %s", actXML)
	}
	var hikAndDahua []model.Camera
	for _, c := range cams {
		if c.DetectedProtocol != "onvif" {
			hikAndDahua = append(hikAndDahua, c)
		}
	}
	actRes, err := batch.ApplyBatchActivate(ctx, hikAndDahua, model.ActivateConfig{Password: "Init@1234"})
	if err != nil {
		t.Fatalf("batch activate failed: %v", err)
	}
	for _, r := range actRes {
		if !r.Success {
			t.Fatalf("activate failed: %+v", r)
		}
	}

	// 5. Batch ONVIF Enable + User Creation
	onvifRes := batch.ApplyBatchOnvif(ctx, hikAndDahua, model.OnvifConfig{
		Enabled:       true,
		CreateUser:    true,
		OnvifUsername: "onvifadmin",
		OnvifPassword: "Onvif@123",
	}, auth)
	for _, r := range onvifRes {
		if !r.Success {
			t.Fatalf("batch ONVIF failed: %+v", r)
		}
	}

	// 6. Batch Backup Config
	backups := batch.ApplyBatchBackup(ctx, cams, auth)
	for _, b := range backups {
		if !b.Success || len(b.Sections) == 0 {
			t.Fatalf("backup failed: %+v", b)
		}
	}

	// 7. CustomNewIP override (CSV import plan)
	customCams := []model.Camera{
		{ID: "x1", IP: "192.168.1.64", CustomNewIP: "10.20.30.55"},
		{ID: "x2", IP: "192.168.1.65", CustomNewIP: "10.20.30.88"},
	}
	plan, err := batch.BuildBatchIPPlan(customCams, model.BatchIPConfig{Mode: "preserve_octet"})
	if err != nil || plan[0].NewIP != "10.20.30.55" || plan[1].NewIP != "10.20.30.88" {
		t.Fatalf("custom IP plan failed: err=%v plan=%+v", err, plan)
	}
}

func TestRTSPBuildAndLiveHandshake(t *testing.T) {
	// Spin up a minimal mock RTSP TCP server responding 200 OK to OPTIONS
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed listening mock RTSP: %v", err)
	}
	defer ln.Close()
	rtspPort := ln.Addr().(*net.TCPAddr).Port

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 1024)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte("RTSP/1.0 200 OK\r\nCSeq: 1\r\nPublic: OPTIONS, DESCRIBE, SETUP, PLAY\r\n\r\n"))
			}(conn)
		}
	}()

	auth := &model.Auth{Username: "admin", Password: "p@ss"}
	m1, s1 := protocol.BuildRTSPURLs(model.Camera{IP: "192.168.1.64", Brand: "Hikvision"}, auth)
	if !strings.Contains(m1, "/Streaming/Channels/101") || !strings.Contains(s1, "/Streaming/Channels/102") {
		t.Fatalf("unexpected Hikvision RTSP URLs: %s | %s", m1, s1)
	}
	m2, s2 := protocol.BuildRTSPURLs(model.Camera{IP: "192.168.1.108", Brand: "Dahua"}, auth)
	if !strings.Contains(m2, "subtype=0") || !strings.Contains(s2, "subtype=1") {
		t.Fatalf("unexpected Dahua RTSP URLs: %s | %s", m2, s2)
	}

	// Test live RTSP handshake via ONVIF GetStreamUri pointing to our mock RTSP port
	onvifMedia := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><trt:GetStreamUriResponse><trt:MediaUri><tt:Uri>rtsp://127.0.0.1:`+strings.Split(ln.Addr().String(), ":")[1]+`/live</tt:Uri></trt:MediaUri></trt:GetStreamUriResponse></s:Body></s:Envelope>`)
	}))
	defer onvifMedia.Close()

	rtspRes := protocol.TestRTSPConnection(context.Background(), model.Camera{
		ID:         "r1",
		IP:         "127.0.0.1",
		MediaXAddr: onvifMedia.URL,
		OpenPorts:  []int{rtspPort},
	}, auth)
	if !rtspRes.Reachable || !strings.Contains(rtspRes.StatusLine, "200 OK") {
		t.Fatalf("expected reachable RTSP 200 OK, got %+v", rtspRes)
	}
}

func TestNewServerExtendedAPIRoutes(t *testing.T) {
	farm := &mockcam.Farm{}
	cams, err := farm.Start()
	if err != nil {
		t.Fatalf("failed starting mock farm: %v", err)
	}
	defer farm.Stop()

	var boundPort int
	app := server.New(os.DirFS(filepath.Join("..", "public")), func() int { return boundPort })
	ts := httptest.NewServer(app)
	defer ts.Close()
	boundPort = ts.Listener.Addr().(*net.TCPAddr).Port

	postJSON := func(p string, body any) *http.Response {
		b, _ := json.Marshal(body)
		res, err := http.Post(ts.URL+p, "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatalf("POST %s failed: %v", p, err)
		}
		return res
	}

	// Snapshot route returns image/jpeg
	snapRes := postJSON("/api/camera/snapshot", map[string]any{
		"camera": cams[0],
		"auth":   map[string]string{"username": "admin", "password": "123"},
	})
	if snapRes.StatusCode != 200 || !strings.Contains(snapRes.Header.Get("Content-Type"), "image/jpeg") {
		t.Fatalf("snapshot endpoint failed: status=%d ct=%s", snapRes.StatusCode, snapRes.Header.Get("Content-Type"))
	}
	_ = snapRes.Body.Close()

	// Ping route
	pingRes := postJSON("/api/batch/ping", map[string]any{"cameras": cams[:2]})
	if pingRes.StatusCode != 200 {
		t.Fatalf("ping endpoint failed: status=%d", pingRes.StatusCode)
	}
	_ = pingRes.Body.Close()

	// Reboot route
	rebRes := postJSON("/api/batch/reboot", map[string]any{
		"cameras": cams[:2],
		"auth":    map[string]string{"username": "admin", "password": "123"},
	})
	if rebRes.StatusCode != 200 {
		t.Fatalf("reboot endpoint failed: status=%d", rebRes.StatusCode)
	}
	_ = rebRes.Body.Close()

	// Activate route
	actRes := postJSON("/api/batch/activate", map[string]any{
		"cameras": cams[:1],
		"config":  map[string]string{"password": "Init@1234"},
	})
	if actRes.StatusCode != 200 {
		t.Fatalf("activate endpoint failed: status=%d", actRes.StatusCode)
	}
	_ = actRes.Body.Close()

	// ONVIF route
	onvifRes := postJSON("/api/batch/onvif", map[string]any{
		"cameras": cams[:2],
		"config":  map[string]any{"enabled": true, "createUser": true, "onvifUsername": "admin", "onvifPassword": "123"},
		"auth":    map[string]string{"username": "admin", "password": "123"},
	})
	if onvifRes.StatusCode != 200 {
		t.Fatalf("onvif endpoint failed: status=%d", onvifRes.StatusCode)
	}
	_ = onvifRes.Body.Close()

	// Backup route
	bkRes := postJSON("/api/batch/backup", map[string]any{
		"cameras": cams[:2],
		"auth":    map[string]string{"username": "admin", "password": "123"},
	})
	if bkRes.StatusCode != 200 {
		t.Fatalf("backup endpoint failed: status=%d", bkRes.StatusCode)
	}
	_ = bkRes.Body.Close()

	// Excel export route (empty list -> 400, valid list -> 200 .xlsx)
	emptyXlsx := postJSON("/api/export/xlsx", map[string]any{"siteName": "Demo", "cameras": []any{}})
	if emptyXlsx.StatusCode != 400 {
		t.Fatalf("expected 400 for empty Excel export, got %d", emptyXlsx.StatusCode)
	}
	_ = emptyXlsx.Body.Close()

	xlsxRes := postJSON("/api/export/xlsx", map[string]any{
		"siteName": "Cong Trinh A",
		"cameras":  cams,
		"auth":     map[string]string{"username": "admin", "password": "123"},
	})
	if xlsxRes.StatusCode != 200 {
		t.Fatalf("expected 200 for Excel export, got %d", xlsxRes.StatusCode)
	}
	if !strings.Contains(xlsxRes.Header.Get("Content-Type"), "spreadsheetml.sheet") {
		t.Fatalf("unexpected Excel Content-Type: %s", xlsxRes.Header.Get("Content-Type"))
	}
	if !strings.Contains(xlsxRes.Header.Get("Content-Disposition"), ".xlsx") {
		t.Fatalf("unexpected Content-Disposition: %s", xlsxRes.Header.Get("Content-Disposition"))
	}
	xlsxBytes, _ := io.ReadAll(xlsxRes.Body)
	_ = xlsxRes.Body.Close()
	if len(xlsxBytes) < 4 || xlsxBytes[0] != 'P' || xlsxBytes[1] != 'K' {
		t.Fatalf("expected valid ZIP/XLSX magic header, got len=%d", len(xlsxBytes))
	}
}

func TestGenerateCameraXLSXValidOOXMLAndContent(t *testing.T) {
	rows := []export.CameraExportRow{
		{
			Camera: model.Camera{
				ID:              "c1",
				IP:              "192.168.1.64",
				Port:            80,
				HTTPPort:        80,
				Gateway:         "192.168.1.1",
				PrefixLength:    24,
				Brand:           "Hikvision",
				Model:           "DS-2DE4225IW-DE",
				SerialNumber:    "SN-HIK-001",
				MAC:             "C0:56:E3:10:20:01",
				FirmwareVersion: "V5.7.12",
				NewOsdName:      "Kho A & B <Cổng 1>",
				CameraType:      "ptz",
				TrackingChannel: 1,
				TrackingState:   "enabled",
				Activated:       model.BoolPtr(true),
				OpenPorts:       []int{80, 554, 8000},
				Online:          model.BoolPtr(true),
				LatencyMs:       model.IntPtr(4),
				DiscoverySource: "Hikvision SADP + ONVIF",
			},
			LastStatus: "Đã đổi IP thành công",
		},
		{
			Camera: model.Camera{
				ID:              "c2",
				IP:              "192.168.1.108",
				Port:            80,
				Brand:           "Dahua",
				Model:           "SD49225XA-HNR",
				MAC:             "E0:BA:AD:20:30:02",
				CameraType:      "fixed",
				Activated:       model.BoolPtr(false),
				Online:          model.BoolPtr(false),
				DiscoverySource: "LAN Port Scan",
			},
		},
	}

	raw, err := export.GenerateCameraXLSX(rows, export.ExportOptions{
		SiteName: "Nhà máy Bình Dương",
		Auth:     &model.Auth{Username: "admin", Password: "secret"},
	})
	if err != nil {
		t.Fatalf("GenerateCameraXLSX failed: %v", err)
	}

	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatalf("output is not a valid ZIP archive: %v", err)
	}

	entries := make(map[string]string)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("failed opening %s: %v", f.Name, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("failed reading %s: %v", f.Name, err)
		}
		// Validate every XML part is strictly well-formed XML
		dec := xml.NewDecoder(bytes.NewReader(data))
		for {
			if _, err := dec.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("malformed XML in %s: %v", f.Name, err)
			}
		}
		entries[f.Name] = string(data)
	}

	for _, req := range []string{"[Content_Types].xml", "xl/workbook.xml", "xl/styles.xml", "xl/worksheets/sheet1.xml", "xl/worksheets/sheet2.xml"} {
		if _, ok := entries[req]; !ok {
			t.Fatalf("missing required OOXML part: %s", req)
		}
	}

	s1 := entries["xl/worksheets/sheet1.xml"]
	for _, needle := range []string{
		"Nhà máy Bình Dương",
		"192.168.1.64",
		"C0:56:E3:10:20:01",
		"SN-HIK-001",
		"Kho A &amp; B &lt;Cổng 1&gt;",
		"/Streaming/Channels/101",
		"Online (4ms)",
		"Chưa kích hoạt",
		"Đã đổi IP thành công",
	} {
		if !strings.Contains(s1, needle) {
			t.Fatalf("sheet1 missing expected content %q", needle)
		}
	}

	s2 := entries["xl/worksheets/sheet2.xml"]
	for _, needle := range []string{"Nhà máy Bình Dương", "Hikvision", "Dahua", "Camera cố định", "Camera PTZ"} {
		if !strings.Contains(s2, needle) {
			t.Fatalf("sheet2 missing expected summary content %q", needle)
		}
	}
}

func TestBatchMotionDetectionStatusToggleAndRoutes(t *testing.T) {
	farm := &mockcam.Farm{}
	cams, err := farm.Start()
	if err != nil {
		t.Fatalf("failed starting mock farm: %v", err)
	}
	defer farm.Stop()

	ctx := context.Background()
	auth := &model.Auth{Username: "admin", Password: "123"}

	var hikAndDahua []model.Camera
	for _, c := range cams {
		if c.DetectedProtocol != "onvif" {
			hikAndDahua = append(hikAndDahua, c)
		}
	}

	// 1. Batch Motion ON with sensitivity=80 & dynamicAnalysis=true
	onRes := batch.ApplyBatchMotion(ctx, hikAndDahua, model.MotionConfig{
		Enabled:         true,
		DynamicAnalysis: model.BoolPtr(true),
		Sensitivity:     model.IntPtr(80),
	}, auth)
	for _, r := range onRes {
		if !r.Success || r.Enabled == nil || !*r.Enabled {
			t.Fatalf("expected motion ON success, got %+v", r)
		}
	}

	// 2. Read live Motion status back
	stOn := batch.ApplyBatchMotionStatus(ctx, hikAndDahua, auth)
	for _, r := range stOn {
		if !r.Supported || r.Enabled == nil || !*r.Enabled || r.State != "enabled" {
			t.Fatalf("expected motion enabled=true, got %+v", r)
		}
		if r.Sensitivity == nil || *r.Sensitivity != 80 {
			t.Fatalf("expected sensitivity 80, got %+v", r)
		}
	}

	// 3. Batch Motion OFF with dynamicAnalysis=false
	offRes := batch.ApplyBatchMotion(ctx, hikAndDahua, model.MotionConfig{
		Enabled:         false,
		DynamicAnalysis: model.BoolPtr(false),
	}, auth)
	for _, r := range offRes {
		if !r.Success || r.Enabled == nil || *r.Enabled {
			t.Fatalf("expected motion OFF success, got %+v", r)
		}
	}
	stOff := batch.ApplyBatchMotionStatus(ctx, hikAndDahua, auth)
	for _, r := range stOff {
		if !r.Supported || r.Enabled == nil || *r.Enabled || r.State != "disabled" {
			t.Fatalf("expected motion disabled, got %+v", r)
		}
	}

	// 4. Verify HTTP routes /api/batch/motion and /api/batch/motion/status
	var boundPort int
	app := server.New(os.DirFS(filepath.Join("..", "public")), func() int { return boundPort })
	ts := httptest.NewServer(app)
	defer ts.Close()
	boundPort = ts.Listener.Addr().(*net.TCPAddr).Port

	b1, _ := json.Marshal(map[string]any{
		"cameras": hikAndDahua,
		"config":  map[string]any{"enabled": true, "sensitivity": 75},
		"auth":    map[string]string{"username": "admin", "password": "123"},
	})
	resp1, err := http.Post(ts.URL+"/api/batch/motion", "application/json", bytes.NewReader(b1))
	if err != nil || resp1.StatusCode != 200 {
		t.Fatalf("POST /api/batch/motion failed: err=%v res=%+v", err, resp1)
	}
	_ = resp1.Body.Close()

	b2, _ := json.Marshal(map[string]any{
		"cameras": hikAndDahua,
		"auth":    map[string]string{"username": "admin", "password": "123"},
	})
	resp2, err := http.Post(ts.URL+"/api/batch/motion/status", "application/json", bytes.NewReader(b2))
	if err != nil || resp2.StatusCode != 200 {
		t.Fatalf("POST /api/batch/motion/status failed: err=%v res=%+v", err, resp2)
	}
	var parsed struct {
		Results []model.BatchMotionStatusResult `json:"results"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&parsed); err != nil || len(parsed.Results) != len(hikAndDahua) || !parsed.Results[0].Supported || parsed.Results[0].State != "enabled" {
		t.Fatalf("unexpected motion status API response: %+v err=%v", parsed, err)
	}
	_ = resp2.Body.Close()
}

func TestSharedStorageSmartMergeAndCloudTeamSync(t *testing.T) {
	ctx := context.Background()

	// Part 1: Two technicians sharing one file (NAS / OneDrive scenario)
	sharedDir := t.TempDir()
	sharedFile := filepath.Join(sharedDir, "company-shared.json")

	mgrA := storage.NewManager(t.TempDir())
	if _, err := mgrA.UpdateSyncConfig(storage.SyncConfig{AuthorName: "Tech A", DataFilePath: sharedFile, CloudMode: "none"}); err != nil {
		t.Fatalf("config A failed: %v", err)
	}
	mgrB := storage.NewManager(t.TempDir())
	if _, err := mgrB.UpdateSyncConfig(storage.SyncConfig{AuthorName: "Tech B", DataFilePath: sharedFile, CloudMode: "none"}); err != nil {
		t.Fatalf("config B failed: %v", err)
	}

	// Tech A saves Project A
	if _, _, err := mgrA.Save(ctx, storage.SharedData{
		Projects: []storage.ProjectProfile{{ID: "proj-a", Name: "Nhà xưởng A", CreatedBy: "Tech A", UpdatedAt: "2026-12-08T10:00:00Z"}},
	}); err != nil {
		t.Fatalf("save A failed: %v", err)
	}
	// Tech B saves Project B (without knowing about Project A yet) -> smart merge keeps BOTH
	mergedB, _, err := mgrB.Save(ctx, storage.SharedData{
		Projects: []storage.ProjectProfile{{ID: "proj-b", Name: "Văn phòng B", CreatedBy: "Tech B", UpdatedAt: "2026-12-08T10:05:00Z"}},
	})
	if err != nil {
		t.Fatalf("save B failed: %v", err)
	}
	ids := map[string]bool{}
	for _, p := range mergedB.Projects {
		ids[p.ID] = true
	}
	if !ids["proj-a"] || !ids["proj-b"] {
		t.Fatalf("expected both proj-a and proj-b after smart merge, got %+v", mergedB.Projects)
	}

	// Deletion tombstone prevents resurrection
	if _, _, err := mgrA.Save(ctx, storage.SharedData{
		DeletedProjects: map[string]string{"proj-a": "2026-12-08T11:00:00Z"},
	}); err != nil {
		t.Fatalf("delete tombstone save failed: %v", err)
	}
	afterDel, _ := mgrB.SyncNow(ctx)
	for _, p := range afterDel.Projects {
		if p.ID == "proj-a" {
			t.Fatal("deleted project proj-a should not resurrect after sync")
		}
	}

	// Part 2: Cloud Sync across 2 laptops (and password stripping)
	var cloudMu sync.Mutex
	var cloudBlob []byte
	cloudServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-team-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		cloudMu.Lock()
		defer cloudMu.Unlock()
		if r.Method == http.MethodGet {
			if len(cloudBlob) == 0 {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(cloudBlob)
			return
		}
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			cloudBlob = b
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer cloudServer.Close()

	laptop1 := storage.NewManager(t.TempDir())
	if _, err := laptop1.UpdateSyncConfig(storage.SyncConfig{
		AuthorName:       "An",
		CloudMode:        "http",
		CloudURL:         cloudServer.URL + "/sync",
		CloudToken:       "secret-team-token",
		IncludePasswords: false,
		AutoSync:         true,
	}); err != nil {
		t.Fatalf("laptop1 cloud config failed: %v", err)
	}

	laptop2 := storage.NewManager(t.TempDir())
	if _, err := laptop2.UpdateSyncConfig(storage.SyncConfig{
		AuthorName: "Binh",
		CloudMode:  "http",
		CloudURL:   cloudServer.URL + "/sync",
		CloudToken: "secret-team-token",
		AutoSync:   true,
	}); err != nil {
		t.Fatalf("laptop2 cloud config failed: %v", err)
	}

	_, status1, err := laptop1.Save(ctx, storage.SharedData{
		Projects: []storage.ProjectProfile{{
			ID: "cloud-p1", Name: "Dự án Cloud 1", CreatedBy: "An", UpdatedAt: "2026-12-08T12:00:00Z",
			Cameras: []model.Camera{{ID: "c1", IP: "192.168.1.64", Password: "SuperSecretPassword"}},
		}},
	})
	if err != nil || !status1.CloudSynced {
		t.Fatalf("laptop1 cloud save failed: err=%v status=%+v", err, status1)
	}

	// Verify camera password was stripped before pushing to Cloud
	cloudMu.Lock()
	if strings.Contains(string(cloudBlob), "SuperSecretPassword") {
		cloudMu.Unlock()
		t.Fatal("camera password must be stripped when IncludePasswords=false")
	}
	cloudMu.Unlock()

	// Laptop 2 syncs and sees Laptop 1's project immediately
	data2, status2 := laptop2.SyncNow(ctx)
	if !status2.CloudSynced {
		t.Fatalf("laptop2 sync failed: %+v", status2)
	}
	foundCloudP1 := false
	for _, p := range data2.Projects {
		if p.ID == "cloud-p1" && p.CreatedBy == "An" {
			foundCloudP1 = true
		}
	}
	if !foundCloudP1 {
		t.Fatalf("laptop2 did not receive cloud-p1: %+v", data2.Projects)
	}

	// Part 3: Verify HTTP /api/storage/* routes
	var boundPort int
	app := server.New(os.DirFS(filepath.Join("..", "public")), func() int { return boundPort })
	app.SetStorage(laptop2)
	ts := httptest.NewServer(app)
	defer ts.Close()
	boundPort = ts.Listener.Addr().(*net.TCPAddr).Port

	stRes, err := http.Get(ts.URL + "/api/storage/state")
	if err != nil || stRes.StatusCode != 200 {
		t.Fatalf("GET /api/storage/state failed: err=%v res=%+v", err, stRes)
	}
	_ = stRes.Body.Close()

	syncRes, err := http.Post(ts.URL+"/api/storage/sync", "application/json", bytes.NewBufferString("{}"))
	if err != nil || syncRes.StatusCode != 200 {
		t.Fatalf("POST /api/storage/sync failed: err=%v res=%+v", err, syncRes)
	}
	_ = syncRes.Body.Close()
}
