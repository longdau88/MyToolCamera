package export

import (
	"archive/zip"
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"mytoolcamera/internal/model"
	"mytoolcamera/internal/netutil"
	"mytoolcamera/internal/protocol"
)

// CameraExportRow represents a camera plus optional UI status text for Excel export.
type CameraExportRow struct {
	model.Camera
	LastStatus string `json:"lastStatus,omitempty"`
}

// ExportOptions configures the generated Excel workbook.
type ExportOptions struct {
	SiteName   string
	ExportedAt time.Time
	Auth       *model.Auth
}

// sanitizeXML strips XML 1.0 illegal control characters and escapes special characters.
func sanitizeXML(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if r == 0x09 || r == 0x0A || r == 0x0D || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF) {
			switch r {
			case '&':
				sb.WriteString("&amp;")
			case '<':
				sb.WriteString("&lt;")
			case '>':
				sb.WriteString("&gt;")
			case '"':
				sb.WriteString("&quot;")
			case '\'':
				sb.WriteString("&apos;")
			default:
				sb.WriteRune(r)
			}
		}
	}
	return sb.String()
}

// colName converts 0-based column index to Excel column letter(s) (0->A, 25->Z, 26->AA).
func colName(idx int) string {
	name := ""
	n := idx + 1
	for n > 0 {
		rem := (n - 1) % 26
		name = string(rune('A'+rem)) + name
		n = (n - 1) / 26
	}
	return name
}

func inlineStrCell(ref string, style int, val string) string {
	return fmt.Sprintf(`<c r="%s" s="%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, ref, style, sanitizeXML(val))
}

func numCell(ref string, style int, val int) string {
	return fmt.Sprintf(`<c r="%s" s="%d"><v>%d</v></c>`, ref, style, val)
}

func formatPorts(ports []int) string {
	if len(ports) == 0 {
		return ""
	}
	parts := make([]string, len(ports))
	for i, p := range ports {
		parts[i] = strconv.Itoa(p)
	}
	return strings.Join(parts, ", ")
}

func cameraTypeLabel(t string) string {
	switch t {
	case "fixed":
		return "Camera cố định"
	case "ptz":
		return "Camera PTZ"
	case "dual":
		return "Hai mắt (cố định + PTZ)"
	default:
		return "Chưa xác định"
	}
}

func trackingLabel(c model.Camera) string {
	if c.CameraType == "fixed" {
		return "Không áp dụng"
	}
	switch c.TrackingState {
	case "enabled":
		return "Đang bật"
	case "disabled":
		return "Đang tắt"
	case "unsupported":
		return "Không hỗ trợ API"
	case "not_applicable":
		return "Không áp dụng"
	default:
		if c.TrackingEnabled != nil {
			if *c.TrackingEnabled {
				return "Đang bật"
			}
			return "Đang tắt"
		}
		return "Chưa xác định"
	}
}

func motionLabel(c model.Camera) string {
	switch c.MotionState {
	case "enabled":
		return "Đang bật"
	case "disabled":
		return "Đang tắt"
	case "unsupported":
		return "Không hỗ trợ API"
	default:
		if c.MotionEnabled != nil {
			if *c.MotionEnabled {
				return "Đang bật"
			}
			return "Đang tắt"
		}
		return "Chưa kiểm tra"
	}
}

// GenerateCameraXLSX creates a valid, styled Microsoft Excel (.xlsx) workbook with 2 sheets:
// "Danh sach Camera" (full device table) and "Tong quan" (summary metrics).
func GenerateCameraXLSX(cameras []CameraExportRow, opts ExportOptions) ([]byte, error) {
	site := strings.TrimSpace(opts.SiteName)
	if site == "" {
		site = "Công trình chung"
	}
	exportedAt := opts.ExportedAt
	if exportedAt.IsZero() {
		exportedAt = time.Now()
	}
	timeStr := exportedAt.Format("02/01/2006 15:04:05")

	sheet1XML := buildDevicesSheetXML(cameras, site, timeStr, opts.Auth)
	sheet2XML := buildSummarySheetXML(cameras, site, timeStr)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	files := []struct {
		name    string
		content string
	}{
		{"[Content_Types].xml", contentTypesXML},
		{"_rels/.rels", rootRelsXML},
		{"docProps/core.xml", buildCorePropsXML(site, exportedAt)},
		{"docProps/app.xml", appPropsXML},
		{"xl/workbook.xml", workbookXML},
		{"xl/_rels/workbook.xml.rels", workbookRelsXML},
		{"xl/styles.xml", stylesXML},
		{"xl/worksheets/sheet1.xml", sheet1XML},
		{"xl/worksheets/sheet2.xml", sheet2XML},
	}

	for _, f := range files {
		w, err := zw.Create(f.name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(f.content)); err != nil {
			return nil, err
		}
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func buildDevicesSheetXML(cameras []CameraExportRow, site, timeStr string, globalAuth *model.Auth) string {
	headers := []string{
		"STT",
		"Địa chỉ IP",
		"Cổng HTTP",
		"Gateway",
		"Subnet Mask",
		"DHCP",
		"Hãng",
		"Model",
		"Serial Number",
		"Địa chỉ MAC",
		"Firmware",
		"Tên OSD",
		"Loại Camera",
		"Kênh PTZ",
		"Tracking PTZ",
		"Motion Detection",
		"Kích hoạt",
		"Cổng mở",
		"Link RTSP Main",
		"Link RTSP Sub",
		"Kết nối (Ping)",
		"Nguồn phát hiện",
		"Trạng thái gần nhất",
	}

	colWidths := make([]int, len(headers))
	for i, h := range headers {
		colWidths[i] = utf8.RuneCountInString(h) + 4
	}
	trackWidth := func(col int, val string) {
		l := utf8.RuneCountInString(val) + 3
		if l > colWidths[col] {
			colWidths[col] = l
		}
	}

	type rowRecord struct {
		stt   int
		cells []string
	}
	records := make([]rowRecord, 0, len(cameras))

	for idx, row := range cameras {
		c := row.Camera
		ip := c.DisplayIP
		if ip == "" {
			ip = c.IP
		}
		port := c.HTTPPort
		if port <= 0 {
			port = c.Port
		}
		if port <= 0 {
			port = 80
		}
		mask := c.SubnetMask
		if mask == "" {
			prefix := c.PrefixLength
			if prefix <= 0 {
				prefix = 24
			}
			mask = netutil.PrefixToMask(prefix)
		}
		dhcpStr := "Tĩnh"
		if c.DHCP {
			dhcpStr = "DHCP"
		}
		brand := c.Brand
		if brand == "" {
			brand = c.Manufacturer
		}
		if brand == "" {
			brand = strings.ToUpper(c.DetectedProtocol)
		}
		osd := c.NewOsdName
		if osd == "" {
			osd = c.OsdName
		}
		if osd == "" {
			osd = c.Name
		}
		ptzCh := c.TrackingChannel
		if ptzCh <= 0 {
			ptzCh = 1
		}
		actStr := "Đã kích hoạt"
		if c.Activated != nil && !*c.Activated {
			actStr = "Chưa kích hoạt"
		}

		// Resolve per-camera auth for RTSP links
		auth := globalAuth
		if c.Username != "" {
			auth = &model.Auth{Username: c.Username, Password: c.Password}
		} else if c.Password != "" {
			u := "admin"
			if globalAuth != nil && globalAuth.Username != "" {
				u = globalAuth.Username
			}
			auth = &model.Auth{Username: u, Password: c.Password}
		}
		rtspMain := c.RTSPMain
		rtspSub := c.RTSPSub
		if rtspMain == "" {
			rtspMain, rtspSub = protocol.BuildRTSPURLs(c, auth)
		}

		pingStr := "Chưa kiểm tra"
		if c.Online != nil {
			if *c.Online {
				ms := 1
				if c.LatencyMs != nil && *c.LatencyMs > 0 {
					ms = *c.LatencyMs
				}
				pingStr = fmt.Sprintf("Online (%dms)", ms)
			} else {
				pingStr = "Offline"
			}
		}

		vals := []string{
			strconv.Itoa(idx + 1),
			ip,
			strconv.Itoa(port),
			c.Gateway,
			mask,
			dhcpStr,
			brand,
			c.Model,
			c.SerialNumber,
			c.MAC,
			c.FirmwareVersion,
			osd,
			cameraTypeLabel(c.CameraType),
			strconv.Itoa(ptzCh),
			trackingLabel(c),
			motionLabel(c),
			actStr,
			formatPorts(c.OpenPorts),
			rtspMain,
			rtspSub,
			pingStr,
			c.DiscoverySource,
			row.LastStatus,
		}
		for col, v := range vals {
			trackWidth(col, v)
		}
		records = append(records, rowRecord{stt: idx + 1, cells: vals})
	}

	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	sb.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)

	// Freeze first 4 rows (Title, Meta, Blank, Header)
	sb.WriteString(`<sheetViews><sheetView tabSelected="1" workbookViewId="0"><pane ySplit="4" topLeftCell="A5" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`)
	sb.WriteString(`<sheetFormatPr defaultRowHeight="20"/>`)

	// Auto-sized columns (capped at reasonable max)
	sb.WriteString(`<cols>`)
	for i, w := range colWidths {
		if w < 8 {
			w = 8
		}
		if w > 52 {
			w = 52
		}
		sb.WriteString(fmt.Sprintf(`<col min="%d" max="%d" width="%d" customWidth="1"/>`, i+1, i+1, w))
	}
	sb.WriteString(`</cols>`)

	sb.WriteString(`<sheetData>`)

	// Row 1: Title
	sb.WriteString(`<row r="1" ht="28" customHeight="1">`)
	sb.WriteString(inlineStrCell("A1", 1, "BÁO CÁO DANH SÁCH CAMERA IP — "+site))
	sb.WriteString(`</row>`)

	// Row 2: Metadata
	sb.WriteString(`<row r="2" ht="20" customHeight="1">`)
	sb.WriteString(inlineStrCell("A2", 2, fmt.Sprintf("Thời gian xuất: %s  |  Tổng số thiết bị: %d  |  Công cụ: MyToolCamera (Go Portable)", timeStr, len(cameras))))
	sb.WriteString(`</row>`)

	// Row 3: Blank spacer
	sb.WriteString(`<row r="3" ht="10" customHeight="1"/>`)

	// Row 4: Table header
	sb.WriteString(`<row r="4" ht="26" customHeight="1">`)
	for i, h := range headers {
		sb.WriteString(inlineStrCell(fmt.Sprintf("%s4", colName(i)), 3, h))
	}
	sb.WriteString(`</row>`)

	// Data rows starting at row 5
	for i, rec := range records {
		rowNum := i + 5
		baseStyle := 4
		numStyle := 6
		if i%2 == 1 {
			baseStyle = 5
			numStyle = 9
		}
		sb.WriteString(fmt.Sprintf(`<row r="%d" ht="20" customHeight="1">`, rowNum))
		for colIdx, val := range rec.cells {
			ref := fmt.Sprintf("%s%d", colName(colIdx), rowNum)
			if colIdx == 0 || colIdx == 2 || colIdx == 13 {
				if n, err := strconv.Atoi(val); err == nil {
					sb.WriteString(numCell(ref, numStyle, n))
					continue
				}
			}
			sb.WriteString(inlineStrCell(ref, baseStyle, val))
		}
		sb.WriteString(`</row>`)
	}

	sb.WriteString(`</sheetData>`)

	// Merge title & meta banners across first 8 columns
	lastCol := colName(len(headers) - 1)
	lastRow := len(records) + 4
	if lastRow < 4 {
		lastRow = 4
	}
	sb.WriteString(fmt.Sprintf(`<autoFilter ref="A4:%s%d"/>`, lastCol, lastRow))
	sb.WriteString(`<mergeCells count="2"><mergeCell ref="A1:H1"/><mergeCell ref="A2:H2"/></mergeCells>`)
	sb.WriteString(`</worksheet>`)
	return sb.String()
}

func buildSummarySheetXML(cameras []CameraExportRow, site, timeStr string) string {
	brandCounts := make(map[string]int)
	typeCounts := make(map[string]int)
	onlineCount := 0
	offlineCount := 0
	unactivatedCount := 0

	for _, row := range cameras {
		c := row.Camera
		brand := c.Brand
		if brand == "" {
			brand = c.Manufacturer
		}
		if brand == "" {
			brand = "Khác / ONVIF"
		}
		brandCounts[brand]++
		typeCounts[cameraTypeLabel(c.CameraType)]++
		if c.Online != nil {
			if *c.Online {
				onlineCount++
			} else {
				offlineCount++
			}
		}
		if c.Activated != nil && !*c.Activated {
			unactivatedCount++
		}
	}

	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	sb.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	sb.WriteString(`<sheetViews><sheetView workbookViewId="0"/></sheetViews>`)
	sb.WriteString(`<sheetFormatPr defaultRowHeight="20"/>`)
	sb.WriteString(`<cols><col min="1" max="1" width="32" customWidth="1"/><col min="2" max="2" width="36" customWidth="1"/></cols>`)
	sb.WriteString(`<sheetData>`)

	rowNum := 1
	addTextRow := func(label, val string) {
		sb.WriteString(fmt.Sprintf(`<row r="%d" ht="22" customHeight="1">`, rowNum))
		sb.WriteString(inlineStrCell(fmt.Sprintf("A%d", rowNum), 7, label))
		sb.WriteString(inlineStrCell(fmt.Sprintf("B%d", rowNum), 8, val))
		sb.WriteString(`</row>`)
		rowNum++
	}
	addNumRow := func(label string, val int) {
		sb.WriteString(fmt.Sprintf(`<row r="%d" ht="22" customHeight="1">`, rowNum))
		sb.WriteString(inlineStrCell(fmt.Sprintf("A%d", rowNum), 7, label))
		sb.WriteString(numCell(fmt.Sprintf("B%d", rowNum), 6, val))
		sb.WriteString(`</row>`)
		rowNum++
	}

	// Banner
	sb.WriteString(`<row r="1" ht="28" customHeight="1">`)
	sb.WriteString(inlineStrCell("A1", 1, "TỔNG QUAN HỆ THỐNG CAMERA"))
	sb.WriteString(`</row>`)
	rowNum = 3

	addTextRow("Tên công trình / Dự án", site)
	addTextRow("Thời gian xuất báo cáo", timeStr)
	addNumRow("Tổng số camera", len(cameras))
	addNumRow("Thiết bị Online (đã Ping)", onlineCount)
	addNumRow("Thiết bị Offline (đã Ping)", offlineCount)
	addNumRow("Camera chưa kích hoạt", unactivatedCount)

	rowNum++
	sb.WriteString(fmt.Sprintf(`<row r="%d" ht="24" customHeight="1">`, rowNum))
	sb.WriteString(inlineStrCell(fmt.Sprintf("A%d", rowNum), 3, "Phân bổ theo hãng"))
	sb.WriteString(inlineStrCell(fmt.Sprintf("B%d", rowNum), 3, "Số lượng"))
	sb.WriteString(`</row>`)
	rowNum++

	brands := make([]string, 0, len(brandCounts))
	for k := range brandCounts {
		brands = append(brands, k)
	}
	sort.Strings(brands)
	for _, b := range brands {
		addNumRow(b, brandCounts[b])
	}

	rowNum++
	sb.WriteString(fmt.Sprintf(`<row r="%d" ht="24" customHeight="1">`, rowNum))
	sb.WriteString(inlineStrCell(fmt.Sprintf("A%d", rowNum), 3, "Phân bổ theo loại camera"))
	sb.WriteString(inlineStrCell(fmt.Sprintf("B%d", rowNum), 3, "Số lượng"))
	sb.WriteString(`</row>`)
	rowNum++

	types := make([]string, 0, len(typeCounts))
	for k := range typeCounts {
		types = append(types, k)
	}
	sort.Strings(types)
	for _, t := range types {
		addNumRow(t, typeCounts[t])
	}

	sb.WriteString(`</sheetData>`)
	sb.WriteString(`<mergeCells count="1"><mergeCell ref="A1:B1"/></mergeCells>`)
	sb.WriteString(`</worksheet>`)
	return sb.String()
}

func buildCorePropsXML(site string, created time.Time) string {
	iso := created.UTC().Format("2006-01-02T15:04:05Z")
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties"
                   xmlns:dc="http://purl.org/dc/elements/1.1/"
                   xmlns:dcterms="http://purl.org/dc/terms/"
                   xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <dc:title>MyToolCamera - %s</dc:title>
  <dc:creator>MyToolCamera</dc:creator>
  <dcterms:created xsi:type="dcterms:W3CDTF">%s</dcterms:created>
  <dcterms:modified xsi:type="dcterms:W3CDTF">%s</dcterms:modified>
</cp:coreProperties>`, sanitizeXML(site), iso, iso)
}

const contentTypesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
  <Default Extension="xml" ContentType="application/xml"/>
  <Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
  <Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
  <Override PartName="/xl/worksheets/sheet2.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
  <Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>
  <Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>
  <Override PartName="/docProps/app.xml" ContentType="application/vnd.openxmlformats-officedocument.extended-properties+xml"/>
</Types>`

const rootRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>
  <Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/extended-properties" Target="docProps/app.xml"/>
</Relationships>`

const appPropsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties">
  <Application>MyToolCamera</Application>
</Properties>`

const workbookXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"
          xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
  <sheets>
    <sheet name="Danh sach Camera" sheetId="1" r:id="rId1"/>
    <sheet name="Tong quan" sheetId="2" r:id="rId2"/>
  </sheets>
</workbook>`

const workbookRelsXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
  <Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
  <Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/>
  <Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>
</Relationships>`

const stylesXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
  <fonts count="5">
    <font><sz val="11"/><color rgb="FF0F172A"/><name val="Segoe UI"/></font>
    <font><b/><sz val="14"/><color rgb="FF1D4ED8"/><name val="Segoe UI"/></font>
    <font><i/><sz val="10"/><color rgb="FF64748B"/><name val="Segoe UI"/></font>
    <font><b/><sz val="11"/><color rgb="FFFFFFFF"/><name val="Segoe UI"/></font>
    <font><b/><sz val="11"/><color rgb="FF0F172A"/><name val="Segoe UI"/></font>
  </fonts>
  <fills count="4">
    <fill><patternFill patternType="none"/></fill>
    <fill><patternFill patternType="gray125"/></fill>
    <fill><patternFill patternType="solid"><fgColor rgb="FF2563EB"/><bgColor indexed="64"/></patternFill></fill>
    <fill><patternFill patternType="solid"><fgColor rgb="FFF8FAFC"/><bgColor indexed="64"/></patternFill></fill>
  </fills>
  <borders count="2">
    <border><left/><right/><top/><bottom/><diagonal/></border>
    <border>
      <left style="thin"><color rgb="FFCBD5E1"/></left>
      <right style="thin"><color rgb="FFCBD5E1"/></right>
      <top style="thin"><color rgb="FFCBD5E1"/></top>
      <bottom style="thin"><color rgb="FFCBD5E1"/></bottom>
      <diagonal/>
    </border>
  </borders>
  <cellStyleXfs count="1">
    <xf numFmtId="0" fontId="0" fillId="0" borderId="0"/>
  </cellStyleXfs>
  <cellXfs count="10">
    <xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>
    <xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1" applyAlignment="1"><alignment vertical="center"/></xf>
    <xf numFmtId="0" fontId="2" fillId="0" borderId="0" xfId="0" applyFont="1" applyAlignment="1"><alignment vertical="center"/></xf>
    <xf numFmtId="0" fontId="3" fillId="2" borderId="1" xfId="0" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment horizontal="center" vertical="center" wrapText="1"/></xf>
    <xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="0" applyBorder="1" applyAlignment="1"><alignment vertical="center"/></xf>
    <xf numFmtId="0" fontId="0" fillId="3" borderId="1" xfId="0" applyFill="1" applyBorder="1" applyAlignment="1"><alignment vertical="center"/></xf>
    <xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="0" applyBorder="1" applyAlignment="1"><alignment horizontal="center" vertical="center"/></xf>
    <xf numFmtId="0" fontId="4" fillId="3" borderId="1" xfId="0" applyFont="1" applyFill="1" applyBorder="1" applyAlignment="1"><alignment vertical="center"/></xf>
    <xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="0" applyBorder="1" applyAlignment="1"><alignment vertical="center"/></xf>
    <xf numFmtId="0" fontId="0" fillId="3" borderId="1" xfId="0" applyFill="1" applyBorder="1" applyAlignment="1"><alignment horizontal="center" vertical="center"/></xf>
  </cellXfs>
</styleSheet>`
