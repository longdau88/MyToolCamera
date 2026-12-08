package model

// Auth represents camera credentials.
type Auth struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// LanInterface describes a local IPv4 network interface.
type LanInterface struct {
	Name         string `json:"name"`
	Address      string `json:"address"`
	Netmask      string `json:"netmask"`
	PrefixLength int    `json:"prefixLength"`
	SubnetCidr   string `json:"subnetCidr"`
	GatewayGuess string `json:"gatewayGuess"`
	MAC          string `json:"mac"`
	IsVirtual    bool   `json:"isVirtual"`
}

// Camera holds discovered or user-updated metadata for an IP camera.
type Camera struct {
	ID                     string   `json:"id"`
	IP                     string   `json:"ip"`
	DisplayIP              string   `json:"displayIp,omitempty"`
	Port                   int      `json:"port"`
	HTTPPort               int      `json:"httpPort,omitempty"`
	CommandPort            int      `json:"commandPort,omitempty"`
	XAddr                  string   `json:"xaddr,omitempty"`
	PTZXAddr               string   `json:"ptzXAddr,omitempty"`
	AnalyticsXAddr         string   `json:"analyticsXAddr,omitempty"`
	MediaXAddr             string   `json:"mediaXAddr,omitempty"`
	ProfileToken           string   `json:"profileToken,omitempty"`
	InterfaceToken         string   `json:"interfaceToken,omitempty"`
	Name                   string   `json:"name,omitempty"`
	Model                  string   `json:"model,omitempty"`
	Manufacturer           string   `json:"manufacturer,omitempty"`
	Brand                  string   `json:"brand,omitempty"`
	ServerHeader           string   `json:"serverHeader,omitempty"`
	SerialNumber           string   `json:"serialNumber,omitempty"`
	FirmwareVersion        string   `json:"firmwareVersion,omitempty"`
	MAC                    string   `json:"mac,omitempty"`
	SubnetMask             string   `json:"subnetMask,omitempty"`
	PrefixLength           int      `json:"prefixLength,omitempty"`
	Gateway                string   `json:"gateway,omitempty"`
	DHCP                   bool     `json:"dhcp"`
	Activated              *bool    `json:"activated,omitempty"`
	OpenPorts              []int    `json:"openPorts,omitempty"`
	OnvifSupported         *bool    `json:"onvifSupported,omitempty"`
	OnvifCapabilitiesKnown bool     `json:"onvifCapabilitiesKnown,omitempty"`
	SadpSupported          bool     `json:"sadpSupported,omitempty"`
	DetectedProtocol       string   `json:"detectedProtocol,omitempty"`
	ProtocolOverride       string   `json:"protocolOverride,omitempty"`
	DiscoverySource        string   `json:"discoverySource,omitempty"`
	CameraType             string   `json:"cameraType,omitempty"`
	TrackingChannel        int      `json:"trackingChannel,omitempty"`
	TrackingEnabled        *bool    `json:"trackingEnabled"`
	TrackingState          string   `json:"trackingState,omitempty"`
	TrackingReason         string   `json:"trackingReason,omitempty"`
	MotionEnabled          *bool    `json:"motionEnabled,omitempty"`
	MotionState            string   `json:"motionState,omitempty"`
	MotionReason           string   `json:"motionReason,omitempty"`
	MotionSensitivity      *int     `json:"motionSensitivity,omitempty"`
	DynamicAnalysis        *bool    `json:"dynamicAnalysis,omitempty"`
	OsdName                string   `json:"osdName,omitempty"`
	NewOsdName             string   `json:"newOsdName,omitempty"`
	CustomNewIP            string   `json:"customNewIp,omitempty"`
	Online                 *bool    `json:"online,omitempty"`
	LatencyMs              *int     `json:"latencyMs,omitempty"`
	RTSPMain               string   `json:"rtspMain,omitempty"`
	RTSPSub                string   `json:"rtspSub,omitempty"`
	Username               string   `json:"username,omitempty"`
	Password               string   `json:"password,omitempty"`
	IsSimulated            bool     `json:"isSimulated,omitempty"`
}

// BoolPtr returns a pointer to a bool value.
func BoolPtr(v bool) *bool { return &v }

// IntPtr returns a pointer to an int value.
func IntPtr(v int) *int { return &v }

// ScanProgress is pushed over SSE during LAN discovery.
type ScanProgress struct {
	Phase   string `json:"phase"`
	Percent int    `json:"percent"`
	Scanned *int   `json:"scanned,omitempty"`
	Total   *int   `json:"total,omitempty"`
	Message string `json:"message,omitempty"`
}

// DeviceInfo holds diagnostic metadata read from Hikvision ISAPI deviceInfo.
type DeviceInfo struct {
	Manufacturer       string `json:"manufacturer"`
	Model              string `json:"model"`
	FirmwareVersion    string `json:"firmwareVersion"`
	SerialNumber       string `json:"serialNumber"`
	DeviceName         string `json:"deviceName"`
	ResponseRecognized bool   `json:"responseRecognized"`
}

// BatchIPConfig defines parameters for batch IP reassignment.
type BatchIPConfig struct {
	Mode          string `json:"mode"`
	StartIP       string `json:"startIp"`
	TargetPrefix3 string `json:"targetPrefix3"`
	SubnetMask    string `json:"subnetMask"`
	PrefixLength  int    `json:"prefixLength"`
	Gateway       string `json:"gateway"`
	DNS           string `json:"dns"`
	DNS2          string `json:"dns2"`
	DHCP          bool   `json:"dhcp"`
	LocalIP       string `json:"localIp"`
}

// BatchIPPlanItem represents a single previewed IP assignment.
type BatchIPPlanItem struct {
	ID           string `json:"id"`
	CurrentIP    string `json:"currentIp"`
	Port         int    `json:"port"`
	Name         string `json:"name"`
	Brand        string `json:"brand"`
	NewIP        string `json:"newIp"`
	PrefixLength int    `json:"prefixLength"`
	Gateway      string `json:"gateway"`
	DNS          string `json:"dns"`
	DNS2         string `json:"dns2"`
	DHCP         bool   `json:"dhcp"`
	Conflict     bool   `json:"conflict"`
}

// BatchIPResult represents the outcome of changing a camera's IP.
type BatchIPResult struct {
	ID           string `json:"id"`
	CurrentIP    string `json:"currentIp"`
	NewIP        string `json:"newIp"`
	PrefixLength int    `json:"prefixLength,omitempty"`
	Gateway      string `json:"gateway,omitempty"`
	DHCP         bool   `json:"dhcp,omitempty"`
	Success      bool   `json:"success"`
	Protocol     string `json:"protocol,omitempty"`
	RebootNeeded bool   `json:"rebootNeeded,omitempty"`
	Message      string `json:"message"`
}

// BatchGatewayResult represents the outcome of changing a camera's gateway.
type BatchGatewayResult struct {
	ID        string `json:"id"`
	CurrentIP string `json:"currentIp"`
	Gateway   string `json:"gateway"`
	Success   bool   `json:"success"`
	Protocol  string `json:"protocol,omitempty"`
	Message   string `json:"message"`
}

// BatchTrackingResult represents the outcome of toggling tracking.
type BatchTrackingResult struct {
	ID       string `json:"id"`
	IP       string `json:"ip"`
	Name     string `json:"name"`
	Success  bool   `json:"success"`
	Enabled  *bool  `json:"enabled"`
	Protocol string `json:"protocol,omitempty"`
	Message  string `json:"message"`
}

// BatchTrackingStatusResult represents the read tracking status for a camera.
type BatchTrackingStatusResult struct {
	ID         string      `json:"id"`
	IP         string      `json:"ip"`
	Supported  bool        `json:"supported"`
	Enabled    *bool       `json:"enabled"`
	State      string      `json:"state"`
	Reason     string      `json:"reason"`
	Protocol   string      `json:"protocol"`
	DeviceInfo *DeviceInfo `json:"deviceInfo"`
}

// PasswordConfig holds parameters for batch password changes.
type PasswordConfig struct {
	NewPassword  string  `json:"newPassword"`
	DelaySeconds float64 `json:"delaySeconds"`
}

// TimeSyncConfig holds parameters for batch time synchronization.
type TimeSyncConfig struct {
	GMTOffset *int   `json:"gmtOffset"`
	LocalISO  string `json:"localIso"`
}

// VideoConfig holds parameters for batch main/sub stream and motion settings.
type VideoConfig struct {
	MainFPS            int    `json:"mainFps"`
	MainBitrate        int    `json:"mainBitrate"`
	MainIframe         int    `json:"mainIframe"`
	BitrateType        string `json:"bitrateType"`
	SubFPS             int    `json:"subFps"`
	SubBitrate         int    `json:"subBitrate"`
	SubIframe          int    `json:"subIframe"`
	SubCodec           string `json:"subCodec"`
	ChangeIframe       bool   `json:"changeIframe"`
	DisableDynAnalysis bool   `json:"disableDynAnalysis"`
	DisableMotionEvent bool   `json:"disableMotionEvent"`
}

// OsdConfig holds parameters for batch OSD updates.
type OsdConfig struct {
	EnableDisplay *bool `json:"enableDisplay"`
}

// SimpleBatchResult is used by password, time, video, OSD, reboot, activate, and ONVIF batch operations.
type SimpleBatchResult struct {
	ID          string `json:"id"`
	IP          string `json:"ip"`
	Success     bool   `json:"success"`
	ChannelName string `json:"channelName,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Message     string `json:"message"`
}

// PingResult reports reachability and latency for a single camera.
type PingResult struct {
	ID        string `json:"id"`
	IP        string `json:"ip"`
	Online    bool   `json:"online"`
	LatencyMs int    `json:"latencyMs"`
	Port      int    `json:"port"`
	Message   string `json:"message"`
}

// ActivateConfig defines parameters for batch first-time camera activation.
type ActivateConfig struct {
	Password string `json:"password"`
	LocalIP  string `json:"localIp"`
}

// OnvifConfig defines parameters for batch ONVIF enablement and user creation.
type OnvifConfig struct {
	Enabled        bool   `json:"enabled"`
	CreateUser     bool   `json:"createUser"`
	OnvifUsername  string `json:"onvifUsername"`
	OnvifPassword  string `json:"onvifPassword"`
}

// RTSPTestResult holds generated RTSP URLs and live handshake probe outcome.
type RTSPTestResult struct {
	ID           string `json:"id"`
	IP           string `json:"ip"`
	RTSPMain     string `json:"rtspMain"`
	RTSPSub      string `json:"rtspSub"`
	Reachable    bool   `json:"reachable"`
	AuthRequired bool   `json:"authRequired"`
	StatusLine   string `json:"statusLine"`
	Message      string `json:"message"`
}

// CameraBackupEntry holds exported configuration snippets for a single camera.
type CameraBackupEntry struct {
	ID       string            `json:"id"`
	IP       string            `json:"ip"`
	Port     int               `json:"port"`
	Brand    string            `json:"brand"`
	Model    string            `json:"model"`
	Serial   string            `json:"serial"`
	MAC      string            `json:"mac"`
	Success  bool              `json:"success"`
	Protocol string            `json:"protocol,omitempty"`
	Sections map[string]string `json:"sections,omitempty"`
	Message  string            `json:"message"`
}

// MotionConfig defines parameters for batch Motion Detection toggling.
type MotionConfig struct {
	Enabled         bool  `json:"enabled"`
	DynamicAnalysis *bool `json:"dynamicAnalysis,omitempty"`
	Sensitivity     *int  `json:"sensitivity,omitempty"`
}

// BatchMotionResult represents the outcome of updating Motion Detection on one camera.
type BatchMotionResult struct {
	ID              string `json:"id"`
	IP              string `json:"ip"`
	Name            string `json:"name"`
	Success         bool   `json:"success"`
	Enabled         *bool  `json:"enabled"`
	DynamicAnalysis *bool  `json:"dynamicAnalysis,omitempty"`
	Sensitivity     *int   `json:"sensitivity,omitempty"`
	Protocol        string `json:"protocol,omitempty"`
	Message         string `json:"message"`
}

// BatchMotionStatusResult represents live Motion Detection status for one camera.
type BatchMotionStatusResult struct {
	ID              string `json:"id"`
	IP              string `json:"ip"`
	Supported       bool   `json:"supported"`
	Enabled         *bool  `json:"enabled"`
	DynamicAnalysis *bool  `json:"dynamicAnalysis,omitempty"`
	Sensitivity     *int   `json:"sensitivity,omitempty"`
	State           string `json:"state"`
	Reason          string `json:"reason"`
	Protocol        string `json:"protocol"`
}
