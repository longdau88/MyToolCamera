package mockcam

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"mytoolcamera/internal/model"
)

var (
	hikEnabledRe   = regexp.MustCompile(`(?i)<enabled>\s*true\s*</enabled>`)
	hikIPAddrRe    = regexp.MustCompile(`(?i)<ipAddress>([^<]+)</ipAddress>`)
	hikDynamicRe   = regexp.MustCompile(`(?i)<addressingType>dynamic</addressingType>`)
	onvifAddrRe    = regexp.MustCompile(`(?i)<(?:tt:)?Address>([^<]+)</(?:tt:)?Address>`)
	onvifPrefixRe  = regexp.MustCompile(`(?i)<(?:tt:)?PrefixLength>(\d+)</(?:tt:)?PrefixLength>`)
	onvifDHCPRe    = regexp.MustCompile(`(?i)<(?:tt:)?DHCP>true</(?:tt:)?DHCP>`)
)

// MockCameraState tracks mutable state for one simulated camera.
type MockCameraState struct {
	mu              sync.Mutex
	Brand           string
	Manufacturer    string
	Model           string
	MAC             string
	IP              string
	Port            int
	PrefixLength    int
	DHCP            bool
	TrackingEnabled bool
	MotionEnabled   bool
	DynamicAnalysis bool
	MotionSens      int
	CameraType      string
	Protocol        string
}

func (s *MockCameraState) GetIP() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.IP
}

func (s *MockCameraState) GetTracking() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.TrackingEnabled
}

// Farm runs 4 simulated IP cameras (Hikvision, Dahua, Uniview ONVIF, KBVision) on 127.0.0.1.
type Farm struct {
	Servers []*http.Server
	Cameras []*MockCameraState
}

// Start launches all 4 mock cameras on ephemeral local ports.
func (f *Farm) Start() ([]model.Camera, error) {
	defs := []*MockCameraState{
		{
			Brand: "Hikvision", Manufacturer: "HIKVISION", Model: "DS-2DE4225IW-DE",
			MAC: "C0:56:E3:10:20:01", IP: "192.168.1.64", PrefixLength: 24,
			TrackingEnabled: false, CameraType: "ptz", Protocol: "hikvision",
		},
		{
			Brand: "Dahua", Manufacturer: "Dahua", Model: "SD49225XA-HNR",
			MAC: "E0:BA:AD:20:30:02", IP: "192.168.1.108", PrefixLength: 24,
			TrackingEnabled: true, CameraType: "dual", Protocol: "dahua",
		},
		{
			Brand: "Uniview", Manufacturer: "Uniview", Model: "IPC6612SR-X25-VG",
			MAC: "48:EA:63:30:40:03", IP: "192.168.1.120", PrefixLength: 24,
			TrackingEnabled: false, CameraType: "ptz", Protocol: "onvif",
		},
		{
			Brand: "KBVision", Manufacturer: "KBVISION", Model: "KX-CAi2205N-PTZ",
			MAC: "3C:EF:8C:40:50:04", IP: "192.168.1.150", PrefixLength: 24,
			TrackingEnabled: false, CameraType: "ptz", Protocol: "dahua",
		},
	}

	for _, st := range defs {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			f.Stop()
			return nil, err
		}
		st.Port = ln.Addr().(*net.TCPAddr).Port
		state := st
		srv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				handleMockRequest(state, w, r)
			}),
		}
		go func() { _ = srv.Serve(ln) }()
		f.Servers = append(f.Servers, srv)
		f.Cameras = append(f.Cameras, state)
	}

	return f.Descriptors(), nil
}

// Descriptors builds Camera descriptors pointing at the local mock HTTP servers.
func (f *Farm) Descriptors() []model.Camera {
	out := make([]model.Camera, 0, len(f.Cameras))
	for _, c := range f.Cameras {
		c.mu.Lock()
		stateStr := "disabled"
		if c.TrackingEnabled {
			stateStr = "enabled"
		}
		out = append(out, model.Camera{
			ID:               fmt.Sprintf("sim-%d", c.Port),
			IP:               "127.0.0.1",
			DisplayIP:        c.IP,
			Port:             c.Port,
			HTTPPort:         c.Port,
			XAddr:            fmt.Sprintf("http://127.0.0.1:%d/onvif/device_service", c.Port),
			PTZXAddr:         fmt.Sprintf("http://127.0.0.1:%d/onvif/ptz_service", c.Port),
			Name:             c.Brand + " " + c.Model,
			Model:            c.Model,
			Manufacturer:     c.Manufacturer,
			Brand:            c.Brand,
			MAC:              c.MAC,
			PrefixLength:     c.PrefixLength,
			DHCP:             c.DHCP,
			OpenPorts:        []int{c.Port},
			OnvifSupported:   model.BoolPtr(true),
			TrackingEnabled:  model.BoolPtr(c.TrackingEnabled),
			TrackingState:    stateStr,
			CameraType:       c.CameraType,
			TrackingChannel:  1,
			DetectedProtocol: c.Protocol,
			DiscoverySource:  "Giả lập (Demo)",
			IsSimulated:      true,
		})
		c.mu.Unlock()
	}
	return out
}

// Stop shuts down all mock servers.
func (f *Farm) Stop() {
	for _, s := range f.Servers {
		_ = s.Close()
	}
	f.Servers = nil
	f.Cameras = nil
}

func handleMockRequest(state *MockCameraState, w http.ResponseWriter, r *http.Request) {
	bodyBytes, _ := io.ReadAll(r.Body)
	body := string(bodyBytes)
	rawURL := r.URL.RequestURI()

	// Hikvision ISAPI AutoTrack
	if strings.HasPrefix(rawURL, "/ISAPI/PTZCtrl/channels/1/autoTrack") {
		if r.Method == http.MethodGet {
			state.mu.Lock()
			en := state.TrackingEnabled
			state.mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprintf(w, "<autoTrack><enabled>%t</enabled></autoTrack>", en)
			return
		}
		if r.Method == http.MethodPut {
			state.mu.Lock()
			state.TrackingEnabled = hikEnabledRe.MatchString(body)
			state.mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, "<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>")
			return
		}
	}

	// Hikvision ISAPI Snapshot
	if strings.HasPrefix(rawURL, "/ISAPI/Streaming/channels/101/picture") || strings.HasPrefix(rawURL, "/cgi-bin/snapshot.cgi") {
		w.Header().Set("Content-Type", "image/jpeg")
		// Minimal valid JPEG SOI + EOI bytes
		_, _ = w.Write([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01, 0xFF, 0xD9})
		return
	}

	// Hikvision ISAPI Reboot, Activate, ONVIF Integrate, ONVIF Users
	if strings.HasPrefix(rawURL, "/ISAPI/System/reboot") ||
		strings.HasPrefix(rawURL, "/ISAPI/System/activate") ||
		strings.HasPrefix(rawURL, "/ISAPI/System/Network/Integrate") ||
		strings.HasPrefix(rawURL, "/ISAPI/Security/ONVIF/users") {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, "<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>")
		return
	}

	// Hikvision ISAPI deviceInfo for backup
	if strings.HasPrefix(rawURL, "/ISAPI/System/deviceInfo") && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = fmt.Fprintf(w, "<DeviceInfo><manufacturer>%s</manufacturer><model>%s</model><serialNumber>SIM-%d</serialNumber></DeviceInfo>", state.Manufacturer, state.Model, state.Port)
		return
	}

	// Hikvision ISAPI Motion Detection
	if strings.HasPrefix(rawURL, "/ISAPI/System/Video/inputs/channels/1/motionDetection") {
		if r.Method == http.MethodGet {
			state.mu.Lock()
			en := state.MotionEnabled
			dyn := state.DynamicAnalysis
			sens := state.MotionSens
			if sens <= 0 {
				sens = 60
			}
			state.mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprintf(w, `<MotionDetection><enabled>%t</enabled><enableHighlight>%t</enableHighlight><MotionDetectionLayout><sensitivityLevel>%d</sensitivityLevel></MotionDetectionLayout></MotionDetection>`, en, dyn, sens)
			return
		}
		if r.Method == http.MethodPut {
			state.mu.Lock()
			state.MotionEnabled = hikEnabledRe.MatchString(body)
			if strings.Contains(body, "<enableHighlight>true</enableHighlight>") {
				state.DynamicAnalysis = true
			} else if strings.Contains(body, "<enableHighlight>false</enableHighlight>") {
				state.DynamicAnalysis = false
			}
			if sm := regexp.MustCompile(`<sensitivityLevel>(\d+)</sensitivityLevel>`).FindStringSubmatch(body); len(sm) >= 2 {
				if v, err := strconv.Atoi(sm[1]); err == nil {
					state.MotionSens = v
				}
			}
			state.mu.Unlock()
			w.Header().Set("Content-Type", "application/xml")
			_, _ = io.WriteString(w, "<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>")
			return
		}
	}

	// Hikvision ISAPI Password, Time, Video, OSD
	if strings.HasPrefix(rawURL, "/ISAPI/Security/users") ||
		strings.HasPrefix(rawURL, "/ISAPI/System/time") ||
		strings.HasPrefix(rawURL, "/ISAPI/Streaming/channels/") ||
		strings.HasPrefix(rawURL, "/ISAPI/System/Video/inputs/channels/") {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "Not Found")
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, "<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>")
		return
	}

	// Hikvision ISAPI Network
	if strings.HasPrefix(rawURL, "/ISAPI/System/Network/interfaces/1") && r.Method == http.MethodPut {
		state.mu.Lock()
		if m := hikIPAddrRe.FindStringSubmatch(body); len(m) >= 2 {
			state.IP = m[1]
		}
		state.DHCP = hikDynamicRe.MatchString(body)
		state.mu.Unlock()
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, "<ResponseStatus><statusCode>1</statusCode><statusString>OK</statusString></ResponseStatus>")
		return
	}

	// Dahua CGI
	if strings.HasPrefix(rawURL, "/cgi-bin/configManager.cgi") ||
		strings.HasPrefix(rawURL, "/cgi-bin/userManager.cgi") ||
		strings.HasPrefix(rawURL, "/cgi-bin/global.cgi") ||
		strings.HasPrefix(rawURL, "/cgi-bin/magicBox.cgi") {
		if strings.Contains(rawURL, "action=getConfig") && strings.Contains(rawURL, "MotionDetect") {
			state.mu.Lock()
			en := state.MotionEnabled
			sens := state.MotionSens
			if sens <= 0 {
				sens = 60
			}
			state.mu.Unlock()
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprintf(w, "table.MotionDetect[0].Enable=%t\r\ntable.MotionDetect[0].MotionDetectWindow[0].Sensitive=%d\r\n", en, sens)
			return
		}
		if strings.Contains(rawURL, "MotionDetect[0].Enable=") {
			state.mu.Lock()
			state.MotionEnabled = strings.Contains(rawURL, "MotionDetect[0].Enable=true")
			if strings.Contains(rawURL, "VideoAnalyseGlobal[0].Enable=true") {
				state.DynamicAnalysis = true
			} else if strings.Contains(rawURL, "VideoAnalyseGlobal[0].Enable=false") {
				state.DynamicAnalysis = false
			}
			if sm := regexp.MustCompile(`Sensitive=(\d+)`).FindStringSubmatch(rawURL); len(sm) >= 2 {
				if v, err := strconv.Atoi(sm[1]); err == nil {
					state.MotionSens = v
				}
			}
			state.mu.Unlock()
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "OK\r\n")
			return
		}
		if strings.Contains(rawURL, "action=getConfig") && strings.Contains(rawURL, "PTZAutoTrack") {
			state.mu.Lock()
			en := state.TrackingEnabled
			state.mu.Unlock()
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprintf(w, "table.PTZAutoTrack[0].Enable=%t\r\n", en)
			return
		}
		if strings.Contains(rawURL, "PTZAutoTrack[0].Enable=") {
			state.mu.Lock()
			state.TrackingEnabled = strings.Contains(rawURL, "Enable=true")
			state.mu.Unlock()
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "OK\r\n")
			return
		}
		if strings.Contains(rawURL, "Network.eth0.IPAddress=") {
			if q, err := url.ParseQuery(r.URL.RawQuery); err == nil {
				state.mu.Lock()
				if ip := q.Get("Network.eth0.IPAddress"); ip != "" {
					state.IP = ip
				}
				state.DHCP = q.Get("Network.eth0.DhcpEnable") == "true"
				state.mu.Unlock()
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "OK\r\n")
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "OK\r\n")
		return
	}

	// ONVIF SOAP endpoints
	if strings.HasPrefix(rawURL, "/onvif/") {
		if strings.Contains(body, "GetDeviceInformation") {
			w.Header().Set("Content-Type", "application/soap+xml")
			_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>
<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:tds="http://www.onvif.org/ver10/device/wsdl">
  <s:Body><tds:GetDeviceInformationResponse>
    <tds:Manufacturer>%s</tds:Manufacturer>
    <tds:Model>%s</tds:Model>
    <tds:FirmwareVersion>V5.7.12</tds:FirmwareVersion>
    <tds:SerialNumber>SIM-%d</tds:SerialNumber>
    <tds:HardwareId>HW-1.0</tds:HardwareId>
  </tds:GetDeviceInformationResponse></s:Body>
</s:Envelope>`, state.Manufacturer, state.Model, state.Port)
			return
		}
		if strings.Contains(body, "SetNetworkInterfaces") {
			state.mu.Lock()
			state.DHCP = onvifDHCPRe.MatchString(body)
			if m := onvifAddrRe.FindStringSubmatch(body); len(m) >= 2 && !state.DHCP {
				state.IP = m[1]
			}
			if m := onvifPrefixRe.FindStringSubmatch(body); len(m) >= 2 {
				if p, err := strconv.Atoi(m[1]); err == nil {
					state.PrefixLength = p
				}
			}
			state.mu.Unlock()
			w.Header().Set("Content-Type", "application/soap+xml")
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><s:Body><tds:SetNetworkInterfacesResponse><tds:RebootNeeded>false</tds:RebootNeeded></tds:SetNetworkInterfacesResponse></s:Body></s:Envelope>`)
			return
		}
		if strings.Contains(body, "SetNetworkDefaultGateway") || strings.Contains(body, "SetDNS") || strings.Contains(body, "SystemReboot") {
			w.Header().Set("Content-Type", "application/soap+xml")
			_, _ = io.WriteString(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body/></s:Envelope>`)
			return
		}
		if strings.Contains(body, "SendAuxiliaryCommand") {
			state.mu.Lock()
			state.TrackingEnabled = strings.Contains(body, "AutoTrack|On")
			state.mu.Unlock()
			w.Header().Set("Content-Type", "application/soap+xml")
			_, _ = io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:tptz="http://www.onvif.org/ver20/ptz/wsdl"><s:Body><tptz:SendAuxiliaryCommandResponse><tptz:AuxiliaryResponse>OK</tptz:AuxiliaryResponse></tptz:SendAuxiliaryCommandResponse></s:Body></s:Envelope>`)
			return
		}
	}

	w.Header().Set("Content-Type", "text/plain")
	_, _ = io.WriteString(w, state.Brand+" Mock Camera")
}
