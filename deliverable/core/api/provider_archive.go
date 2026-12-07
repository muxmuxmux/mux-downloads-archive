package api

import (
	"archive/zip"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/mautrix-meta/pkg/metaid"
	"most/core/sources/exports"
	"most/core/sources/fileimport"
	"most/core/store"
)

type providerArchiveRequest struct {
	ArchiveFD                int    `json:"archive_fd"`
	CollectionKey            string `json:"collection_key"`
	ManifestDigest           string `json:"manifest_digest"`
	PartIndex                int    `json:"part_index"`
	PartCount                int    `json:"part_count"`
	AccountID                string `json:"account_id"`
	ArchiveKey               string `json:"archive_key"`
	KeepWaiting              bool   `json:"keep_waiting"`
	Incremental              bool   `json:"incremental"`
	URL                      string `json:"url"`
	Cookie                   string `json:"cookie"`
	UserAgent                string `json:"user_agent"`
	InstagramDeliveryProfile string `json:"instagram_delivery_profile"`
}

func metaExportProfileDigest(network, providerID string) string {
	if providerID == "" || strings.Trim(providerID, "0123456789") != "" {
		return ""
	}
	hash := sha256.Sum256([]byte(network + "/profile\n" + providerID))
	return hex.EncodeToString(hash[:])
}

func (c *Core) verifyMetaExportProfile(owner, evidence string) bool {
	if len(evidence) != sha256.Size*2 {
		return false
	}
	account, err := c.Store.GetAccount(c.ctx, owner)
	if err != nil || account == nil {
		return false
	}
	var identity string
	switch account.Network {
	case "messenger":
		// The Meta bridge verifies c_user against this login ID at login.
		identity = account.LoginID
	case "instagram":
		// The bridge login ID is Instagram's EIMU. The authenticated
		// Instagram web cookie uses the corresponding original profile ID.
		login, err := c.bridgeLogin(account)
		if err != nil {
			return false
		}
		meta, _ := login.Metadata.(*metaid.UserLoginMetadata)
		if meta == nil {
			return false
		}
		identity = meta.IGID
	default:
		return false
	}
	expected := metaExportProfileDigest(account.Network, identity)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(evidence)) == 1
}

// facebookArchiveHost covers Facebook's front hosts, its bigzipfiles host and Meta's file CDNs.
func facebookArchiveHost(host string) bool {
	host = strings.ToLower(host)
	return host == "facebook.com" || strings.HasSuffix(host, ".facebook.com") ||
		strings.HasSuffix(host, ".fbcdn.net") || strings.HasSuffix(host, ".fbsbx.com")
}

func instagramArchiveHost(host string) bool {
	host = strings.ToLower(host)
	return host == "instagram.com" || strings.HasSuffix(host, ".instagram.com") ||
		strings.HasSuffix(host, ".fbcdn.net") || strings.HasSuffix(host, ".cdninstagram.com")
}

func instagramArchiveSignIn(u *url.URL) bool {
	path := strings.ToLower(strings.Trim(u.Path, "/"))
	return path == "login.php" || path == "login" || path == "accounts/login" ||
		strings.HasPrefix(path, "accounts/login/") || path == "checkpoint" ||
		strings.HasPrefix(path, "checkpoint/") || path == "challenge" || strings.HasPrefix(path, "challenge/")
}

type instagramArchiveTransport struct {
	cookies func(location, profile string) (string, bool)
	profile string
	base    http.RoundTripper
}

func (t instagramArchiveTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	u, ok := exports.HTTPS(request.URL.String())
	if !ok || u.Fragment != "" || !instagramArchiveHost(u.Hostname()) || request.Method != http.MethodGet {
		return nil, exports.ErrUntrustedURL
	}
	if instagramArchiveSignIn(u) {
		return nil, exports.ErrSignIn
	}
	cookies, matched := t.cookies(u.String(), t.profile)
	if !matched {
		return nil, exports.ErrSignIn
	}
	if len(cookies) > 16384 || strings.ContainsAny(cookies, "\r\n\x00") {
		return nil, exports.ErrArchiveTransport
	}
	request = request.Clone(request.Context())
	request.Header.Del("Cookie")
	request.Header.Del("Referer")
	if cookies != "" {
		request.Header.Set("Cookie", cookies)
	}
	return t.base.RoundTrip(request)
}

func archiveDownloadHosts(kind string) []string {
	switch kind {
	case fileimport.LinkedIn:
		return []string{"www.linkedin.com"}
	case fileimport.Facebook:
		return []string{"accountscenter.facebook.com", "www.facebook.com", "m.facebook.com", "facebook.com"}
	case fileimport.Instagram:
		return []string{"accountscenter.instagram.com", "www.instagram.com", "m.instagram.com", "instagram.com"}
	}
	return nil
}

func (c *Core) importProviderArchive(p providerArchiveRequest) (map[string]string, error) {
	kind, err := c.fileImportKind(p.AccountID)
	if err != nil {
		return nil, err
	}
	status, err := c.Store.FileImportStatus(c.ctx, store.FileImportAccountID(p.AccountID))
	if err != nil || status.ExportState == "" {
		return nil, errors.New("Accept export setup for this account first")
	}
	u, ok := exports.HTTPS(p.URL)
	if !ok || len(p.URL) > 16384 || u.Fragment != "" ||
		!strings.HasPrefix(u.Path, "/") || len(p.Cookie) > 16384 || len(p.UserAgent) > 1024 {
		return map[string]string{"issue": "link_origin"}, nil
	}
	hosts := archiveDownloadHosts(kind)
	metaKind := kind == fileimport.Instagram || kind == fileimport.Facebook
	if p.ArchiveFD < 0 || p.ArchiveFD > 0 && (!metaKind || p.InstagramDeliveryProfile == "") {
		return map[string]string{"issue": "archive"}, nil
	}
	// A Meta delivery is the browser-identical Android transfer. Facebook's is only ever an Android file.
	delivery := metaKind && p.InstagramDeliveryProfile != ""
	if delivery {
		host := instagramArchiveHost(u.Hostname())
		if kind == fileimport.Facebook {
			host = facebookArchiveHost(u.Hostname())
		}
		if !host || strings.Contains(p.URL, "#") {
			return map[string]string{"issue": "link_origin"}, nil
		}
		if kind == fileimport.Facebook && p.ArchiveFD == 0 {
			return map[string]string{"issue": "archive"}, nil
		}
		if p.Cookie != "" || (p.ArchiveFD == 0 && c.cfg.InstagramArchiveCookies == nil) ||
			!c.verifyMetaExportProfile(p.AccountID, p.InstagramDeliveryProfile) {
			return map[string]string{"issue": "account"}, nil
		}
	} else if p.InstagramDeliveryProfile != "" || !slices.Contains(hosts, u.Hostname()) {
		return map[string]string{"issue": "link_origin"}, nil
	}
	endpoints := exports.Endpoints{Downloads: hosts}
	client := endpoints.Client(nil, nil, 20*time.Second, exports.ErrSignIn)
	if delivery {
		client.Transport = instagramArchiveTransport{c.cfg.InstagramArchiveCookies, p.InstagramDeliveryProfile, http.DefaultTransport}
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return exports.ErrUntrustedURL
			}
			req.Header.Del("Referer")
			req.Header.Del("Cookie")
			return nil
		}
	} else {
		redirect := client.CheckRedirect
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if req.URL.Hostname() != u.Hostname() {
				req.Header.Del("Cookie")
			}
			return redirect(req, via)
		}
	}
	header := http.Header{"User-Agent": {p.UserAgent}, "Accept": {"application/zip, application/octet-stream"}}
	if p.Cookie != "" {
		header.Set("Cookie", p.Cookie)
	}
	if kind == fileimport.LinkedIn && !c.verifyLinkedInExportProfile(p.AccountID, p.Cookie, p.UserAgent) {
		return map[string]string{"issue": "account"}, nil
	}
	if !delivery && (kind == fileimport.Facebook || kind == fileimport.Instagram) {
		field, network := "c_user", "messenger"
		if kind == fileimport.Instagram {
			field, network = "ds_user_id", "instagram"
		}
		request := http.Request{Header: header}
		cookies := request.CookiesNamed(field)
		if len(cookies) != 1 || !c.verifyMetaExportProfile(p.AccountID, metaExportProfileDigest(network, cookies[0].Value)) {
			return map[string]string{"issue": "account"}, nil
		}
	}
	if p.CollectionKey != "" {
		if kind != fileimport.Facebook && kind != fileimport.Instagram {
			return map[string]string{"issue": "archive"}, nil
		}
		collection, err := c.Store.MetaArchiveCollection(c.ctx, p.AccountID, p.CollectionKey, p.ManifestDigest, p.PartCount)
		if err != nil || p.PartIndex < 1 || p.PartIndex > collection.PartCount {
			return map[string]string{"issue": "collection"}, nil
		}
	} else if p.ManifestDigest != "" || p.PartIndex != 0 || p.PartCount != 0 {
		return map[string]string{"issue": "collection"}, nil
	}
	partFailure := func(issue string) map[string]string {
		if p.CollectionKey != "" {
			_ = c.Store.SetMetaArchivePartIssue(c.ctx, p.AccountID, p.CollectionKey, p.ManifestDigest, p.PartCount, p.PartIndex, issue)
			c.fileExportStatusChanged(p.AccountID)
		}
		return map[string]string{"issue": issue}
	}
	ctx, watch, cancel := watchProgress(c.ctx, providerArchiveIdle, providerArchiveLimit)
	defer cancel()
	parseFailure := func(err error) map[string]string {
		issue := providerArchiveParseIssue(err)
		if watch.Stalled(ctx) {
			issue = "stalled"
		}
		stage, section, class := fileimport.Classify(err)
		c.log.Info().Str("stage", "parse_result").Str("result", issue).Str("parse_stage", stage).
			Str("section", section).Str("error_class", class).Msg("Provider archive")
		return partFailure(issue)
	}
	var archive interface {
		io.ReadSeeker
		io.ReaderAt
	}
	rangeSignIn := func() bool { return false }
	if p.ArchiveFD > 0 {
		file, openErr := openImport(p.ArchiveFD, "", "instagram-archive")
		if openErr != nil {
			return partFailure("archive"), nil
		}
		defer file.Close()
		if info, statErr := file.Stat(); statErr != nil || !info.Mode().IsRegular() || info.Size() < 22 {
			return partFailure("archive"), nil
		}
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return partFailure("archive"), nil
		}
		archive = file
		c.log.Info().Str("stage", "range_ready").Str("transfer_mode", "android_browser_file").Msg("Provider archive")
	} else {
		c.log.Info().Str("stage", "range_start").Msg("Provider archive")
		var rangeReader *exports.ZipRangeReader
		if delivery {
			rangeReader, err = exports.OpenZipDelivery(ctx, client, u.String(), header, c.cfg.CacheDir)
		} else {
			rangeReader, err = exports.OpenZipRanges(ctx, client, u.String(), header)
		}
		if err != nil {
			issue := "download"
			switch {
			case errors.Is(err, exports.ErrNoRanges):
				issue = "ranges"
			case errors.Is(err, exports.ErrSignIn):
				issue = "sign_in"
			case errors.Is(err, exports.ErrArchiveUnavailable):
				issue = "unavailable"
			case delivery && errors.Is(err, exports.ErrUntrustedURL):
				issue = "link_origin"
			}
			if delivery && issue == "sign_in" {
				issue = "instagram_archive_sign_in"
			}
			if watch.Stalled(ctx) {
				issue = "stalled"
			}
			zipStage, prefix, stream, media := exports.ZipFailureClasses(err)
			html := exports.ZIPHTMLDeliveryClasses(err)
			if delivery && zipStage == "signature" && prefix == "html_like" {
				issue = "instagram_archive_html"
				if html.RequiresSignIn() {
					issue = "instagram_archive_sign_in"
				}
			}
			c.log.Info().Str("stage", "range_result").Str("result", issue).
				Str("range_reason", exports.RangeFailureReason(err)).Str("zip_stage", zipStage).
				Str("prefix_class", prefix).Str("stream_class", stream).Str("media_class", media).
				Str("final_host_class", html.Host).Str("redirect_count", html.Redirects).
				Str("set_cookie_presence", html.SetCookie).Str("title_marker", html.Title).
				Str("refresh_marker", html.Refresh).Msg("Provider archive")
			return partFailure(issue), nil
		}
		defer rangeReader.Close()
		archive = rangeReader
		rangeSignIn = rangeReader.SignInRequired
		c.log.Info().Str("stage", "range_ready").Str("transfer_mode", rangeReader.TransferMode()).Msg("Provider archive")
	}
	switch kind {
	case fileimport.LinkedIn:
		// This helper owns parsing and storage; report its combined boundary only.
		c.log.Info().Str("stage", "linkedin_import_start").Msg("Provider archive")
		_, err = c.importLinkedInArchive(p.AccountID, archive, p.ArchiveKey, p.KeepWaiting)
		if err != nil {
			var failure *fileimport.Failure
			if errors.As(err, &failure) || watch.Stalled(ctx) {
				return parseFailure(err), nil
			}
			c.log.Info().Str("stage", "linkedin_import_result").Str("result", "save").Msg("Provider archive")
			return partFailure("save"), nil
		}
	case fileimport.Facebook, fileimport.Instagram:
		c.log.Info().Str("stage", "parse_start").Msg("Provider archive")
		var records []fileimport.Record
		var stats fileimport.Stats
		records, stats, err = fileimport.ReadStats(archive, kind)
		if delivery && rangeSignIn() {
			c.log.Info().Str("stage", "parse_result").Str("result", "instagram_archive_sign_in").Msg("Provider archive")
			return partFailure("instagram_archive_sign_in"), nil
		}
		if p.CollectionKey != "" && errors.Is(err, fileimport.ErrNoSupportedEntries) {
			records, err = []fileimport.Record{}, nil
		}
		if err != nil {
			return parseFailure(err), nil
		}
		{
			c.log.Info().Str("stage", "parse_ready").Int("records", len(records)).Int("files", stats.Files).
				Int("rows", stats.Rows).Int("skipped_rows", stats.Skipped).Msg("Provider archive")
			entries, convertErr := fileimport.DirectoryEntries(kind, p.AccountID, records)
			err = convertErr
			if err == nil {
				content := sha256.New()
				err = json.NewEncoder(content).Encode(records)
				if err != nil {
					return partFailure("archive"), nil
				}
				digest := hex.EncodeToString(content.Sum(nil))
				if p.CollectionKey != "" {
					digest, err = metaArchivePartDigest(archive, records)
					if delivery && rangeSignIn() {
						return partFailure("instagram_archive_sign_in"), nil
					}
					if err != nil {
						return partFailure("archive"), nil
					}
				}
				key := p.ArchiveKey
				if key == "" {
					key = digest
				}
				release := watch.hold()
				_, changed, err := c.Store.ApplyReadyMetaArchive(ctx, p.AccountID, entries,
					store.MetaArchiveReceipt{Key: key, ContentDigest: digest, CollectionKey: p.CollectionKey, ManifestDigest: p.ManifestDigest, PartIndex: p.PartIndex, PartCount: p.PartCount}, p.Incremental || p.CollectionKey != "")
				release()
				if err != nil {
					if errors.Is(err, store.ErrMetaArchiveCollection) {
						return partFailure("collection"), nil
					}
					c.log.Info().Str("stage", "store_result").Str("result", "save").Msg("Provider archive")
					return partFailure("save"), nil
				}
				if changed {
					c.fileImportChanged(p.AccountID)
				}
				// The standard last step of an import; its counts land on the import's status.
				_, _ = c.matchImport(p.AccountID)
				result := map[string]string{"status": "imported", "archive_key": key}
				if p.CollectionKey != "" {
					row, err := c.Store.MetaArchiveCollection(ctx, p.AccountID, p.CollectionKey, p.ManifestDigest, p.PartCount)
					if err != nil {
						return map[string]string{"issue": "collection"}, nil
					}
					result["archive_key"] = p.CollectionKey
					result["collection_state"] = row.State
					result["completed_parts"] = strconv.Itoa(row.CompletedParts)
					result["part_count"] = strconv.Itoa(row.PartCount)
					result["part_state"] = row.Parts[p.PartIndex-1].State
				}
				return result, nil
			}
		}
	default:
		return nil, errors.New("Unsupported export account")
	}
	if err != nil {
		stage := "parse_result"
		if kind == fileimport.LinkedIn {
			stage = "linkedin_import_result"
		}
		c.log.Info().Str("stage", stage).Str("result", "archive").Msg("Provider archive")
		return partFailure("archive"), nil
	}
	if kind == fileimport.LinkedIn {
		c.log.Info().Str("stage", "linkedin_import_result").Str("result", "imported").Msg("Provider archive")
	}
	return map[string]string{"status": "imported"}, nil
}

// Hash bounded central-directory metadata and parsed supported data without reading media bodies.
func metaArchivePartDigest(file interface {
	io.ReadSeeker
	io.ReaderAt
}, records []fileimport.Record) (string, error) {
	size, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return "", err
	}
	z, err := zip.NewReader(file, size)
	if err != nil {
		return "", err
	}
	type entry struct {
		Name                     string
		CRC                      uint32
		Compressed, Uncompressed uint64
		Method                   uint16
	}
	rows := make([]entry, 0, len(z.File))
	for _, f := range z.File {
		rows = append(rows, entry{f.Name, f.CRC32, f.CompressedSize64, f.UncompressedSize64, f.Method})
	}
	slices.SortFunc(rows, func(a, b entry) int { return strings.Compare(a.Name, b.Name) })
	h := sha256.New()
	encoder := json.NewEncoder(h)
	if err = encoder.Encode(rows); err != nil {
		return "", err
	}
	if err = encoder.Encode(records); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// providerArchiveParseIssue maps a parser failure to a fixed issue the import UI explains.
func providerArchiveParseIssue(err error) string {
	switch _, _, class := fileimport.Classify(err); class {
	case fileimport.ClassHTMLExport:
		return "archive_html"
	case fileimport.ClassNoSupported:
		return "archive_no_data"
	case fileimport.ClassNotZip:
		return "archive_not_zip"
	case fileimport.ClassHeader, fileimport.ClassFormat, fileimport.ClassNoReadableRows:
		return "archive_format"
	case fileimport.ClassTooLarge:
		return "archive_too_large"
	}
	return "archive"
}
