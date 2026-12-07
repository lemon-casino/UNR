package guesttools

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	dndMaxEntries     = 20000
	dndMaxDepth       = 32
	dndMaxExtractSize = 2 << 30 // 2 GiB safety ceiling per drag transfer
	dndPollFreshTTL   = 35 * time.Second
	dndStageCleanup   = 2 * time.Hour
)

// ErrGuestToolsDnDUnavailable indicates the VM is not running a Guest Tools v10+
// drag-and-drop listener yet (caller can fall back to ReimsShare).
var ErrGuestToolsDnDUnavailable = errors.New("guest tools drag-and-drop agent not connected")

// HostDropItem is one validated host file or directory queued for macOS Desktop.
type HostDropItem struct {
	ArchiveName string `json:"name"`
	HostPath    string `json:"-"`
	IsDir       bool   `json:"is_dir"`
}

// DropPoint holds normalized [0, 1] client-area drop coordinates inside a VM display window.
type DropPoint struct {
	X     float64
	Y     float64
	Valid bool
}

type pendingHostDrop struct {
	id        string
	items     []HostDropItem
	dropPt    DropPoint
	destLabel string
	createdAt time.Time
	doneCh    chan error
}

// GuestDragOutResult reports files/folders streamed from macOS back to Windows.
type GuestDragOutResult struct {
	Status   string   // "ok" | "empty" | "baseline" | "error"
	Paths    []string // top-level extracted host paths inside StageDir
	StageDir string
	Error    string
}

type pendingDragOutReq struct {
	id           string
	baselineOnly bool
	stageRoot    string
	createdAt    time.Time
	uploading    bool
	uploadCh     chan struct{}
	resultCh     chan GuestDragOutResult
}

func sanitizeArchiveTopName(raw string) string {
	name := strings.TrimSpace(filepath.Base(raw))
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	name = strings.ReplaceAll(name, "\x00", "")
	if name == "" || name == "." || name == ".." {
		return "item"
	}
	return name
}

func uniqueNameInSet(used map[string]bool, desired string, isDir bool) string {
	key := strings.ToLower(desired)
	if !used[key] {
		used[key] = true
		return desired
	}
	ext := ""
	stem := desired
	if !isDir {
		if e := filepath.Ext(desired); e != "" && e != desired {
			ext = e
			stem = strings.TrimSuffix(desired, e)
		}
	}
	for n := 2; n < 10000; n++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, n, ext)
		ck := strings.ToLower(cand)
		if !used[ck] {
			used[ck] = true
			return cand
		}
	}
	return fmt.Sprintf("%s-%d%s", stem, time.Now().UnixNano(), ext)
}

// IsDnDReady reports whether the VM has an active Guest Tools v10+ DnD inbox loop.
func (s *Server) IsDnDReady(vmName string) bool {
	s.mu.RLock()
	vm := s.vms[vmName]
	s.mu.RUnlock()
	if vm == nil {
		return false
	}
	s.mu.RLock()
	ready := vm.dndInboxWaiters > 0 || time.Since(vm.lastDnDInboxPoll) < dndPollFreshTTL
	s.mu.RUnlock()
	return ready
}

// DeliverHostDropToDesktop queues one or more host files/folders for direct
// streaming onto the guest Desktop via Guest Tools, and waits until the guest
// acknowledges completion (or ctx cancels).
func (s *Server) DeliverHostDropToDesktop(ctx context.Context, vmName string, paths []string) ([]string, error) {
	names, _, err := s.DeliverHostDropWithPoint(ctx, vmName, paths, DropPoint{})
	return names, err
}

// DeliverHostDropWithPoint queues one or more host files/folders with optional
// normalized client-area drop coordinates so guest agents (such as Linux Guest
// Tools) can deliver directly into an open folder/terminal under the drop point.
func (s *Server) DeliverHostDropWithPoint(ctx context.Context, vmName string, paths []string, pt DropPoint) ([]string, string, error) {
	items, err := collectHostDropItems(paths)
	if err != nil {
		return nil, "", err
	}
	if len(items) == 0 {
		return nil, "", errors.New("no readable files or folders to send")
	}

	s.mu.Lock()
	vm := s.vms[vmName]
	if vm == nil {
		s.mu.Unlock()
		return nil, "", ErrGuestToolsNotConnected
	}
	ready := vm.dndInboxWaiters > 0 || time.Since(vm.lastDnDInboxPoll) < dndPollFreshTTL
	if !ready {
		s.mu.Unlock()
		return nil, "", ErrGuestToolsDnDUnavailable
	}
	vm.dndSeq++
	dropID := fmt.Sprintf("drop-%d-%d", time.Now().UnixMilli(), vm.dndSeq)
	item := &pendingHostDrop{
		id:        dropID,
		items:     items,
		dropPt:    pt,
		createdAt: time.Now(),
		doneCh:    make(chan error, 1),
	}
	vm.dndInboxQueue = append(vm.dndInboxQueue, item)
	vm.dndInboxActive[dropID] = item
	ch := vm.dndInboxNotify
	vm.dndInboxNotify = make(chan struct{})
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}

	names := make([]string, len(items))
	for i, it := range items {
		names[i] = it.ArchiveName
	}

	select {
	case dropErr := <-item.doneCh:
		if dropErr != nil {
			return nil, "", dropErr
		}
		return names, item.destLabel, nil
	case <-ctx.Done():
		s.mu.Lock()
		delete(vm.dndInboxActive, dropID)
		for i, q := range vm.dndInboxQueue {
			if q.id == dropID {
				vm.dndInboxQueue = append(vm.dndInboxQueue[:i], vm.dndInboxQueue[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
		return nil, "", ctx.Err()
	}
}

func collectHostDropItems(paths []string) ([]HostDropItem, error) {
	used := make(map[string]bool, len(paths))
	items := make([]HostDropItem, 0, len(paths))
	var firstErr error
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		st, err := os.Stat(p)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !st.Mode().IsRegular() && !st.IsDir() {
			continue
		}
		name := uniqueNameInSet(used, sanitizeArchiveTopName(p), st.IsDir())
		items = append(items, HostDropItem{
			ArchiveName: name,
			HostPath:    p,
			IsDir:       st.IsDir(),
		})
	}
	if len(items) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return items, nil
}

// RequestGuestDragOut asks macOS Guest Tools v10 to inspect NSPasteboardNameDrag.
// When baselineOnly is true, the guest simply records the current changeCount
// without streaming files. When baselineOnly is false and new files/folders are
// being dragged, the guest streams them as a tar archive into stageRoot/<id>/.
func (s *Server) RequestGuestDragOut(ctx context.Context, vmName, stageRoot string, baselineOnly bool) (GuestDragOutResult, error) {
	s.mu.Lock()
	vm := s.vms[vmName]
	if vm == nil {
		s.mu.Unlock()
		return GuestDragOutResult{}, ErrGuestToolsNotConnected
	}
	ready := vm.dndOutWaiters > 0 || time.Since(vm.lastDnDOutPoll) < dndPollFreshTTL
	if !ready {
		s.mu.Unlock()
		return GuestDragOutResult{}, ErrGuestToolsDnDUnavailable
	}
	vm.dndSeq++
	dragID := fmt.Sprintf("drag-%d-%d", time.Now().UnixMilli(), vm.dndSeq)
	req := &pendingDragOutReq{
		id:           dragID,
		baselineOnly: baselineOnly,
		stageRoot:    stageRoot,
		createdAt:    time.Now(),
		uploadCh:     make(chan struct{}),
		resultCh:     make(chan GuestDragOutResult, 1),
	}
	// Prune stale unstarted baseline probes so a prior in-VM drag/click never
	// stalls an urgent drag-out probe (or piles up redundant baselines).
	if len(vm.dndOutQueue) > 0 {
		kept := vm.dndOutQueue[:0]
		for _, q := range vm.dndOutQueue {
			if q.baselineOnly {
				delete(vm.dndOutActive, q.id)
				select {
				case q.resultCh <- GuestDragOutResult{Status: "baseline"}:
				default:
				}
				continue
			}
			kept = append(kept, q)
		}
		vm.dndOutQueue = kept
	}
	vm.dndOutQueue = append(vm.dndOutQueue, req)
	vm.dndOutActive[dragID] = req
	ch := vm.dndOutNotify
	vm.dndOutNotify = make(chan struct{})
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}

	cleanup := func() {
		s.mu.Lock()
		delete(vm.dndOutActive, dragID)
		for i, q := range vm.dndOutQueue {
			if q.id == dragID {
				vm.dndOutQueue = append(vm.dndOutQueue[:i], vm.dndOutQueue[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
	}

	// Phase 1: wait for guest osascript probe to either finish (empty/baseline)
	// or start streaming the tar upload. Cold JXA/AppKit launch in a VM can take
	// 1-2s, so give real probes a generous window while staying non-blocking on
	// the Windows mouse hook thread.
	probeWait := 4000 * time.Millisecond
	if baselineOnly {
		probeWait = 2000 * time.Millisecond
	}
	probeTimer := time.NewTimer(probeWait)
	defer probeTimer.Stop()

	select {
	case res := <-req.resultCh:
		cleanup()
		return res, nil
	case <-req.uploadCh:
		// Guest started streaming tar payload; wait until full upload finishes or ctx cancels.
		select {
		case res := <-req.resultCh:
			cleanup()
			return res, nil
		case <-ctx.Done():
			cleanup()
			return GuestDragOutResult{}, ctx.Err()
		}
	case <-probeTimer.C:
		cleanup()
		return GuestDragOutResult{Status: "empty"}, nil
	case <-ctx.Done():
		cleanup()
		return GuestDragOutResult{}, ctx.Err()
	}
}

func (s *Server) liveDnDVM(r *http.Request) *registeredVM {
	snap := s.authenticate(r)
	if snap == nil {
		return nil
	}
	s.mu.RLock()
	vm := s.vms[snap.name]
	s.mu.RUnlock()
	return vm
}

func (s *Server) handleDnDInbox(w http.ResponseWriter, r *http.Request) {
	vm := s.liveDnDVM(r)
	if vm == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	waitSec := 0
	if raw := r.URL.Query().Get("wait"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			waitSec = min(v, MaxLongPollSec)
		}
	}

	s.mu.Lock()
	vm.dndInboxWaiters++
	vm.lastDnDInboxPoll = time.Now()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		vm.dndInboxWaiters--
		vm.lastDnDInboxPoll = time.Now()
		s.mu.Unlock()
	}()

	pop := func() (*pendingHostDrop, <-chan struct{}) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(vm.dndInboxQueue) > 0 {
			it := vm.dndInboxQueue[0]
			vm.dndInboxQueue = vm.dndInboxQueue[1:]
			return it, nil
		}
		return nil, vm.dndInboxNotify
	}

	item, ch := pop()
	if item == nil && waitSec > 0 {
		timer := time.NewTimer(time.Duration(waitSec) * time.Second)
		defer timer.Stop()
		for item == nil {
			select {
			case <-r.Context().Done():
				return
			case <-timer.C:
				w.WriteHeader(http.StatusNoContent)
				return
			case <-ch:
				item, ch = pop()
			}
		}
	}
	if item == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	names := make([]string, len(item.items))
	for i, it := range item.items {
		names[i] = it.ArchiveName
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Drop-Id", item.id)
	payload := map[string]any{
		"id":    item.id,
		"count": len(names),
		"names": names,
	}
	if item.dropPt.Valid {
		w.Header().Set("X-Drop-X", fmt.Sprintf("%.4f", item.dropPt.X))
		w.Header().Set("X-Drop-Y", fmt.Sprintf("%.4f", item.dropPt.Y))
		payload["drop_x"] = item.dropPt.X
		payload["drop_y"] = item.dropPt.Y
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) handleDnDInboxArchive(w http.ResponseWriter, r *http.Request) {
	vm := s.liveDnDVM(r)
	if vm == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dropID := strings.TrimSpace(r.URL.Query().Get("id"))
	s.mu.RLock()
	item := vm.dndInboxActive[dropID]
	s.mu.RUnlock()
	if item == nil {
		http.Error(w, "drop not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Cache-Control", "no-store")
	if err := writeHostDropTar(w, item.items); err != nil {
		// Response headers already flushed; caller's tar/curl sees truncated stream and reports error on ack.
		return
	}
}

func (s *Server) handleDnDInboxAck(w http.ResponseWriter, r *http.Request) {
	vm := s.liveDnDVM(r)
	if vm == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dropID := strings.TrimSpace(r.URL.Query().Get("id"))
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	dest := strings.TrimSpace(r.URL.Query().Get("dest"))
	if len(dest) > 128 {
		dest = dest[:128]
	}
	s.mu.Lock()
	item := vm.dndInboxActive[dropID]
	delete(vm.dndInboxActive, dropID)
	if item != nil && dest != "" {
		item.destLabel = dest
	}
	s.mu.Unlock()
	if item != nil {
		var ackErr error
		if status != "" && status != "ok" {
			ackErr = fmt.Errorf("guest desktop copy failed (%s)", status)
		}
		select {
		case item.doneCh <- ackErr:
		default:
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleDnDDragOut(w http.ResponseWriter, r *http.Request) {
	vm := s.liveDnDVM(r)
	if vm == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	waitSec := 0
	if raw := r.URL.Query().Get("wait"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			waitSec = min(v, MaxLongPollSec)
		}
	}

	s.mu.Lock()
	vm.dndOutWaiters++
	vm.lastDnDOutPoll = time.Now()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		vm.dndOutWaiters--
		vm.lastDnDOutPoll = time.Now()
		s.mu.Unlock()
	}()

	pop := func() (*pendingDragOutReq, <-chan struct{}) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(vm.dndOutQueue) > 0 {
			req := vm.dndOutQueue[0]
			vm.dndOutQueue = vm.dndOutQueue[1:]
			return req, nil
		}
		return nil, vm.dndOutNotify
	}

	req, ch := pop()
	if req == nil && waitSec > 0 {
		timer := time.NewTimer(time.Duration(waitSec) * time.Second)
		defer timer.Stop()
		for req == nil {
			select {
			case <-r.Context().Done():
				return
			case <-timer.C:
				w.WriteHeader(http.StatusNoContent)
				return
			case <-ch:
				req, ch = pop()
			}
		}
	}
	if req == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	mode := "probe"
	if req.baselineOnly {
		mode = "baseline"
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("X-Drag-Id", req.id)
	w.Header().Set("X-Drag-Mode", mode)
	_, _ = io.WriteString(w, mode+"\n")
}

func (s *Server) handleDnDDragOutResult(w http.ResponseWriter, r *http.Request) {
	vm := s.liveDnDVM(r)
	if vm == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dragID := strings.TrimSpace(r.URL.Query().Get("id"))
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status == "" {
		status = "empty"
	}
	s.mu.Lock()
	req := vm.dndOutActive[dragID]
	delete(vm.dndOutActive, dragID)
	s.mu.Unlock()
	if req != nil {
		select {
		case req.resultCh <- GuestDragOutResult{Status: status}:
		default:
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleDnDDragOutUpload(w http.ResponseWriter, r *http.Request) {
	vm := s.liveDnDVM(r)
	if vm == nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	dragID := strings.TrimSpace(r.URL.Query().Get("id"))
	s.mu.Lock()
	req := vm.dndOutActive[dragID]
	if req != nil && !req.uploading {
		req.uploading = true
		close(req.uploadCh)
	}
	s.mu.Unlock()
	if req == nil {
		http.Error(w, "drag session not found", http.StatusNotFound)
		return
	}
	if req.stageRoot == "" {
		http.Error(w, "staging directory not configured", http.StatusInternalServerError)
		return
	}

	cleanupOldDnDStages(req.stageRoot, dndStageCleanup)
	stageDir := filepath.Join(req.stageRoot, dragID)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		select {
		case req.resultCh <- GuestDragOutResult{Status: "error", Error: err.Error()}:
		default:
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	topPaths, err := extractGuestDragTar(r.Body, stageDir)
	s.mu.Lock()
	delete(vm.dndOutActive, dragID)
	s.mu.Unlock()

	if err != nil {
		_ = os.RemoveAll(stageDir)
		select {
		case req.resultCh <- GuestDragOutResult{Status: "error", Error: err.Error()}:
		default:
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(topPaths) == 0 {
		_ = os.RemoveAll(stageDir)
		select {
		case req.resultCh <- GuestDragOutResult{Status: "empty"}:
		default:
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	select {
	case req.resultCh <- GuestDragOutResult{Status: "ok", Paths: topPaths, StageDir: stageDir}:
	default:
	}
	w.WriteHeader(http.StatusOK)
}

func writeHostDropTar(w io.Writer, items []HostDropItem) error {
	tw := tar.NewWriter(w)
	entries := 0
	for _, item := range items {
		if err := addHostItemToTar(tw, item.HostPath, item.ArchiveName, 0, &entries); err != nil {
			_ = tw.Close()
			return err
		}
	}
	return tw.Close()
}

func addHostItemToTar(tw *tar.Writer, hostPath, tarPath string, depth int, entries *int) error {
	if depth > dndMaxDepth || *entries >= dndMaxEntries {
		return nil
	}
	info, err := os.Lstat(hostPath)
	if err != nil {
		return err
	}
	// Never follow symlinks across dropped trees.
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	cleanTar := path.Clean(strings.ReplaceAll(tarPath, "\\", "/"))
	if cleanTar == "." || cleanTar == "/" || strings.HasPrefix(cleanTar, "/") || strings.HasPrefix(cleanTar, "..") {
		return fmt.Errorf("invalid archive path %q", tarPath)
	}

	if info.IsDir() {
		*entries++
		hdr := &tar.Header{
			Typeflag: tar.TypeDir,
			Name:     cleanTar + "/",
			Mode:     0o755,
			ModTime:  info.ModTime(),
			Format:   tar.FormatPAX,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		dirEntries, err := os.ReadDir(hostPath)
		if err != nil {
			return err
		}
		for _, de := range dirEntries {
			name := de.Name()
			if name == "" || name == "." || name == ".." {
				continue
			}
			childHost := filepath.Join(hostPath, name)
			childTar := cleanTar + "/" + name
			if err := addHostItemToTar(tw, childHost, childTar, depth+1, entries); err != nil {
				return err
			}
		}
		return nil
	}

	if !info.Mode().IsRegular() {
		return nil
	}
	*entries++
	f, err := os.Open(hostPath)
	if err != nil {
		return err
	}
	defer f.Close()

	mode := int64(0o644)
	if info.Mode().Perm()&0o111 != 0 {
		mode = 0o755
	}
	hdr := &tar.Header{
		Typeflag: tar.TypeReg,
		Name:     cleanTar,
		Size:     info.Size(),
		Mode:     mode,
		ModTime:  info.ModTime(),
		Format:   tar.FormatPAX,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if _, err := io.CopyN(tw, f, info.Size()); err != nil {
		return err
	}
	return nil
}

func sanitizeWindowsComponent(part string) string {
	// Replace characters disallowed in Windows NTFS filenames.
	repl := strings.NewReplacer(
		"<", "_",
		">", "_",
		":", "_",
		`"`, "_",
		"|", "_",
		"?", "_",
		"*", "_",
	)
	out := repl.Replace(part)
	out = strings.TrimRight(out, ". ")
	if out == "" {
		return "_"
	}
	return out
}

func cleanGuestTarPath(raw string) ([]string, bool) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	s = strings.TrimPrefix(s, "./")
	s = strings.TrimSuffix(s, "/")
	if s == "" || s == "." || strings.HasPrefix(s, "/") {
		return nil, false
	}
	rawParts := strings.Split(s, "/")
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return nil, false
		}
		parts = append(parts, sanitizeWindowsComponent(p))
	}
	if len(parts) == 0 || len(parts) > dndMaxDepth {
		return nil, false
	}
	// Skip macOS AppleDouble metadata sidecar entries (`._*`).
	if strings.HasPrefix(parts[len(parts)-1], "._") {
		return nil, false
	}
	return parts, true
}

func extractGuestDragTar(r io.Reader, stageDir string) ([]string, error) {
	tr := tar.NewReader(io.LimitReader(r, dndMaxExtractSize+64<<20))
	absStage, err := filepath.Abs(stageDir)
	if err != nil {
		return nil, err
	}
	var (
		totalBytes int64
		entryCount int
		topSeen    = make(map[string]bool)
		topPaths   []string
	)
	recordTop := func(topName string) {
		if topSeen[topName] {
			return
		}
		topSeen[topName] = true
		topPaths = append(topPaths, filepath.Join(absStage, topName))
	}

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read guest drag archive: %w", err)
		}
		entryCount++
		if entryCount > dndMaxEntries {
			return nil, fmt.Errorf("guest drag archive exceeds %d entries", dndMaxEntries)
		}
		parts, ok := cleanGuestTarPath(hdr.Name)
		if !ok {
			continue
		}
		target := filepath.Join(append([]string{absStage}, parts...)...)
		rel, relErr := filepath.Rel(absStage, target)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("archive path escapes staging directory: %q", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return nil, err
			}
			recordTop(parts[0])
		case tar.TypeReg, tar.TypeRegA:
			if hdr.Size < 0 || totalBytes+hdr.Size > dndMaxExtractSize {
				return nil, fmt.Errorf("guest drag archive exceeds size limit")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return nil, err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fs.FileMode(0o644))
			if err != nil {
				return nil, err
			}
			n, copyErr := io.CopyN(f, tr, hdr.Size)
			closeErr := f.Close()
			if copyErr != nil || closeErr != nil {
				return nil, errors.Join(copyErr, closeErr)
			}
			totalBytes += n
			if !hdr.ModTime.IsZero() {
				_ = os.Chtimes(target, hdr.ModTime, hdr.ModTime)
			}
			recordTop(parts[0])
		default:
			// Ignore symlinks, hardlinks, FIFOs, devices, and PAX headers.
		}
	}
	return topPaths, nil
}

func cleanupOldDnDStages(stageRoot string, maxAge time.Duration) {
	entries, err := os.ReadDir(stageRoot)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(stageRoot, e.Name()))
		}
	}
}
