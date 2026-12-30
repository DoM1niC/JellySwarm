package transcode

import (
	"path/filepath"
	"slices"
	"strings"
)

const mimePlaylist = "application/vnd.apple.mpegurl"

// mimeTypes enthält, was als Medium, Segment, Playlist oder Datei ausgeliefert wird (Tabellen aus MimeTypes.cs und dem Paket MimeTypes).
var mimeTypes = map[string]string{
	".m3u8": mimePlaylist, ".mpegts": "video/mp2t", ".mpd": "application/dash+xml",
	".aac": "audio/aac", ".ac3": "audio/ac3", ".ape": "audio/x-ape", ".dsf": "audio/dsf", ".dsp": "audio/dsp", ".flac": "audio/flac",
	".m4b": "audio/mp4", ".mp3": "audio/mpeg", ".vorbis": "audio/vorbis", ".webma": "audio/webm", ".wv": "audio/x-wavpack",
	".xsp": "audio/xsp", ".m4a": "audio/mp4", ".mp4a": "audio/mp4", ".oga": "audio/ogg", ".ogg": "audio/ogg", ".opus": "audio/ogg",
	".wav": "audio/wav", ".wma": "audio/x-ms-wma", ".mka": "audio/x-matroska", ".mp2": "audio/mpeg", ".mpga": "audio/mpeg",
	".aif": "audio/x-aiff", ".aiff": "audio/x-aiff", ".mid": "audio/midi", ".weba": "audio/webm", ".eac3": "audio/eac3",
	".3gp": "video/3gpp", ".asf": "video/x-ms-asf", ".avi": "video/x-msvideo", ".f4v": "video/x-f4v", ".flv": "video/x-flv",
	".m2v": "video/mpeg", ".m4v": "video/x-m4v", ".mk3d": "video/x-matroska", ".mkv": "video/x-matroska", ".mov": "video/quicktime",
	".mp4": "video/mp4", ".mpeg": "video/mpeg", ".mpg": "video/mpeg", ".ogv": "video/ogg", ".ts": "video/mp2t", ".vob": "video/x-ms-vob",
	".webm": "video/webm", ".wmv": "video/x-ms-wmv", ".m2ts": "video/mp2t", ".mts": "video/mp2t", ".m2t": "video/mp2t",
	".iso": "application/x-iso9660-image",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".tbn": "image/jpeg", ".png": "image/png", ".webp": "image/webp", ".gif": "image/gif",
	".bmp": "image/bmp", ".tif": "image/tiff", ".tiff": "image/tiff", ".avif": "image/avif", ".heic": "image/heic", ".heif": "image/heif",
	".pdf": "application/pdf", ".epub": "application/epub+zip", ".mobi": "application/x-mobipocket-ebook",
	".azw3": "application/vnd.amazon.ebook", ".cb7": "application/x-cb7", ".cba": "application/x-cba", ".cbr": "application/vnd.comicbook-rar",
	".cbt": "application/x-cbt", ".cbz": "application/vnd.comicbook+zip",
}

var videoExtensions = []string{".divx", ".dvr-ms", ".img", ".ogm", ".rec", ".rmvb", ".wtv"}

// MimeType ist MimeTypes.GetMimeType.
func MimeType(name string) string { return mimeType(name, "application/octet-stream") }

// mimeType liefert den MIME-Typ zur Endung, sonst def.
func mimeType(name, def string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if m, ok := mimeTypes[ext]; ok {
		return m
	}
	if slices.Contains(videoExtensions, ext) {
		return "video/" + ext[1:]
	}
	return def
}
