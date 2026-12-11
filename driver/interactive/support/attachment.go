package support

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MergeEnv returns base env with entries from extra overriding same-key entries.
// This prevents duplicate keys (e.g. two PATH entries) which cause the override
// to be silently ignored on Linux (getenv returns the first match).
func MergeEnv(base, extra []string) []string {
	keys := make(map[string]bool, len(extra))
	for _, e := range extra {
		if k, _, ok := strings.Cut(e, "="); ok {
			keys[k] = true
		}
	}
	merged := make([]string, 0, len(base)+len(extra))
	for _, e := range base {
		if k, _, ok := strings.Cut(e, "="); ok && keys[k] {
			continue
		}
		merged = append(merged, e)
	}
	return append(merged, extra...)
}

// InjectedAgentEnv returns the env vars cc-connect injects into a spawned
// agent process so in-process extensions can learn cc-connect's runtime state.
// The CC_ prefix marks these vars as cc-connect's public extension contract,
// alongside CC_PROJECT / CC_SESSION_KEY / CC_DATA_DIR that the engine injects
// as session env.
//
// Currently only the permission mode is exposed:
//
//	CC_PERMISSION_MODE — the session's permission mode ("default" | "yolo").
//	    Extensions such as the pi permission-gate read it to auto-approve tool
//	    calls in yolo mode. An empty mode returns nil, so non-yolo sessions see
//	    no injected var.
//
// Kept as a single core helper so every agent opts into the same convention
// instead of hardcoding the variable name; extending the contract (e.g.
// CC_MODEL, CC_THINKING) only means extending this function.
func InjectedAgentEnv(mode string) []string {
	if mode == "" {
		return nil
	}
	return []string{"CC_PERMISSION_MODE=" + mode}
}

// SaveFilesToDisk saves file attachments to disk and returns the list of
// absolute file paths. Agents can reference these paths in their prompts so
// the CLI can read them with built-in tools.
//
// Layout:
//
//	messageID == "": <workDir>/.cc-connect/attachments/<sanitized_name>
//	messageID != "": <workDir>/.cc-connect/attachments/<messageID>/<sanitized_name>
//
// Scoping files to a per-message subdirectory (issue #1552) prevents the
// silent-overwrite data loss that occurred when two different messages
// happened to carry attachments with the same filename: under the old flat
// layout, the second os.WriteFile truncated the first file while the
// returned paths slice still referenced the (now overwritten) target by
// name — leaving callers with N path entries pointing at 1 surviving file.
// With messageID-scoped subdirs, two uploads with the same filename land
// in different directories and both survive. Duplicate names within one message
// receive a numeric suffix rather than replacing an earlier attachment.
//
// workDir may be absolute or relative; the returned paths are always
// absolute. When workDir is relative, filepath.Abs resolves it against
// the cc-connect process's current working directory, so callers running
// from different cwd contexts (especially those where the agent's
// "workDir" is itself relative to the user's home, like "~/project") still
// get paths the agent can actually open. An empty workDir falls back to
// the process cwd, which is a reasonable last-resort default for
// misconfigured deploys.
//
// The attachment FileName is treated as untrusted user input (it comes
// from the IM/HTTP upload metadata) and is sanitized to a basename before
// being joined into the attachments directory. Without this,
// FileName="../../escape.txt" was written outside the intended attachments
// directory.
//
// messageID is also treated as untrusted: it is sanitized to a basename
// (same rules as FileName) before being joined into the attachments dir.
// Real platform message IDs are alphanumeric / dash / underscore, but a
// hostile or buggy platform could send anything.
//
// Fallback (messageID == ""):
//
//	Used by older callers that have not been updated to thread messageID
//	through. Each file is written to a unique tempfile in the attachments
//	dir, then atomically linked (os.Link) to the final sanitized name. If
//	the final name already exists, the link fails loudly (no silent
//	overwrite) and the file is skipped. This protects against within-call
//	collisions but does not protect against concurrent calls racing on the
//	same name — that case is fixed only when messageID is provided.
func SaveFilesToDisk(workDir, messageID string, files []FileAttachment) []string {
	if len(files) == 0 {
		return nil
	}
	// Absolutize workDir so the returned paths are usable no matter where the
	// process is invoked from. See issue #1459: when workDir is relative
	// (e.g. ".cc-connect" or "project/sub"), the agent's prompt referenced
	// ".cc-connect/attachments/<file>" while the file actually landed at
	// workDir/.cc-connect/attachments/<file> — a path mismatch that lost
	// every attachment.
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		// Fall back to the original input. filepath.Join on a relative
		// workDir is still better than failing the whole save, and
		// AppendFileRefs below defensively absolutizes anyway.
		absWorkDir = workDir
		slog.Warn("SaveFilesToDisk: filepath.Abs failed, using raw workDir", "workDir", workDir, "error", err)
	}
	attachDir := filepath.Join(absWorkDir, ".cc-connect", "attachments")
	scoped := false
	if messageID != "" {
		safeMid := sanitizeAttachmentFileName(messageID)
		if safeMid == "" {
			slog.Warn("SaveFilesToDisk: messageID sanitized to empty, falling back to flat layout", "messageID", messageID)
		} else {
			attachDir = filepath.Join(attachDir, safeMid)
			scoped = true
		}
	}
	if err := os.MkdirAll(attachDir, 0o755); err != nil {
		slog.Warn("SaveFilesToDisk: mkdir failed", "dir", attachDir, "error", err)
	}

	var paths []string
	for i, f := range files {
		fname := sanitizeAttachmentFileName(f.FileName)
		if fname == "" {
			fname = fmt.Sprintf("file_%d_%d", time.Now().UnixNano(), i)
		}
		fpath := filepath.Join(attachDir, fname)
		if scoped {
			var ok bool
			fpath, ok = writeUniqueNoOverwrite(attachDir, fname, f.Data)
			if !ok {
				continue
			}
		} else {
			// Fallback: write to a unique tempfile, then atomic-link to
			// the final name. If the final name already exists, refuse to
			// overwrite — fail loudly rather than silently truncating the
			// previous upload.
			if !writeAtomicNoOverwrite(attachDir, fname, f.Data) {
				continue
			}
		}
		paths = append(paths, fpath)
		slog.Debug("SaveFilesToDisk: file saved", "path", fpath, "name", f.FileName, "mime", f.MimeType, "size", len(f.Data))
	}
	return paths
}

// writeUniqueNoOverwrite creates a new file without replacing an existing name.
// A numeric suffix is added when the sanitized name is already present.
func writeUniqueNoOverwrite(dir, name string, data []byte) (string, bool) {
	for i := 0; ; i++ {
		candidate := name
		if i > 0 {
			ext := filepath.Ext(name)
			stem := strings.TrimSuffix(name, ext)
			candidate = fmt.Sprintf("%s_%d%s", stem, i, ext)
		}
		path := filepath.Join(dir, candidate)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			slog.Error("SaveFilesToDisk: create failed", "path", path, "error", err)
			return "", false
		}
		if _, err := file.Write(data); err != nil {
			_ = file.Close()
			_ = os.Remove(path)
			slog.Error("SaveFilesToDisk: write failed", "path", path, "error", err)
			return "", false
		}
		if err := file.Close(); err != nil {
			_ = os.Remove(path)
			slog.Error("SaveFilesToDisk: close failed", "path", path, "error", err)
			return "", false
		}
		return path, true
	}
}

// writeAtomicNoOverwrite writes data to a unique tempfile in dir, then
// hard-links it to dir/name. If dir/name already exists, the link step
// fails and the function returns false without writing — no silent
// overwrite. Returns true on success.
func writeAtomicNoOverwrite(dir, name string, data []byte) bool {
	tmp, err := os.CreateTemp(dir, ".tmp_*")
	if err != nil {
		slog.Error("SaveFilesToDisk: CreateTemp failed", "dir", dir, "error", err)
		return false
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		if cerr := tmp.Close(); cerr != nil {
			slog.Warn("SaveFilesToDisk: tempfile close failed during write-failure cleanup", "tmp", tmpName, "error", cerr)
		}
		if rerr := os.Remove(tmpName); rerr != nil {
			slog.Warn("SaveFilesToDisk: tempfile remove failed during write-failure cleanup", "tmp", tmpName, "error", rerr)
		}
		slog.Error("SaveFilesToDisk: tempfile write failed", "tmp", tmpName, "error", err)
		return false
	}
	if err := tmp.Close(); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil {
			slog.Warn("SaveFilesToDisk: tempfile remove failed during close-failure cleanup", "tmp", tmpName, "error", rerr)
		}
		slog.Error("SaveFilesToDisk: tempfile close failed", "tmp", tmpName, "error", err)
		return false
	}
	target := filepath.Join(dir, name)
	if err := os.Link(tmpName, target); err != nil {
		if rerr := os.Remove(tmpName); rerr != nil {
			slog.Warn("SaveFilesToDisk: tempfile remove failed during link-failure cleanup", "tmp", tmpName, "error", rerr)
		}
		slog.Error("SaveFilesToDisk: refusing to overwrite existing file",
			"path", target, "error", err)
		return false
	}
	if err := os.Remove(tmpName); err != nil {
		slog.Warn("SaveFilesToDisk: tempfile remove failed after successful link", "tmp", tmpName, "error", err)
	}
	return true
}

// sanitizeAttachmentFileName reduces a user-supplied attachment filename to a
// safe basename suitable for joining into an attachment directory. It strips
// any directory components (both `/` and `\`, the latter so Linux strips
// Windows-style paths too) and rejects parent / current-directory references.
// Returns "" when the input cannot produce a safe basename, so callers can
// fall back to a generated name.
func sanitizeAttachmentFileName(name string) string {
	// Normalize backslashes to forward slashes so filepath.Base on any OS
	// strips Windows-style separators in attacker-supplied paths too.
	name = filepath.ToSlash(name)
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	if name == "" || name == "." || name == ".." {
		return ""
	}
	return name
}

// AppendFileRefs appends file path references to a prompt string.
//
// File paths are defensively absolutized so the prompt handed to the agent
// always points at a real on-disk location, even when a caller passed a
// relative path by mistake. This guards against the issue #1459 class of
// bugs where the prompt referenced ".cc-connect/attachments/<file>" while
// the file actually landed at the absolute version of workDir. Absolute
// inputs are passed through unchanged. An unresolvable relative path falls
// back to the raw input rather than dropping the reference.
func AppendFileRefs(prompt string, filePaths []string) string {
	if len(filePaths) == 0 {
		return prompt
	}
	if prompt == "" {
		prompt = "Please analyze the attached file(s)."
	}
	abs := make([]string, len(filePaths))
	for i, p := range filePaths {
		if filepath.IsAbs(p) {
			abs[i] = p
			continue
		}
		if a, err := filepath.Abs(p); err == nil {
			abs[i] = a
		} else {
			abs[i] = p
		}
	}
	return prompt + "\n\n(Files saved locally, please read them: " + strings.Join(abs, ", ") + ")"
}

// ExtFromMime maps an image MIME type to a file extension. Attachments that
// arrive without a filename (Feishu image messages carry only bytes + MIME)
// must still land on disk with a usable extension, otherwise downstream agents
// have to guess the format from the bytes.
func ExtFromMime(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/bmp":
		return ".bmp"
	default:
		return ".png"
	}
}

// AppendImageRefs appends saved image paths to the prompt. Kept separate from
// AppendFileRefs so the wording tells the agent these are images the user sent
// and that it should open them to see the content.
func AppendImageRefs(prompt string, imagePaths []string) string {
	if len(imagePaths) == 0 {
		return prompt
	}
	if prompt == "" {
		prompt = "Please look at the attached image(s)."
	}
	abs := make([]string, len(imagePaths))
	for i, p := range imagePaths {
		if filepath.IsAbs(p) {
			abs[i] = p
			continue
		}
		if a, err := filepath.Abs(p); err == nil {
			abs[i] = a
		} else {
			abs[i] = p
		}
	}
	return prompt + "\n\n(The user attached image(s), saved locally — read the file(s) to view them: " + strings.Join(abs, ", ") + ")"
}

func RedactToken(text, token string) string {
	if token == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, token, "[REDACTED]")
}
