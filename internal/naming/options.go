package naming

import (
	"strings"
	"sync"

	"git.3dns.eu/3DNS/instant-server/internal/dto"
)

// Options enthält alle Regeln, nach denen Dateinamen gelesen werden (NamingOptions im Original). Unveränderlich.
type Options struct {
	video, audio, subtitle, lyric, stub map[string]struct{}

	episodes      []*episodeExpr
	multiEpisodes []*episodeExpr
	named         []*episodeExpr // benannte episodes, danach multiEpisodes

	extras        []ExtraRule
	extraFolders  map[string]dto.ExtraType
	stacks        []stackRule
	cleanDates    []*regex
	cleanStrings  []*regex
	bookParts     []*regex
	bookNames     []*regex
	albumPrefixes []string
	artistFolders []string
}

type episodeExpr struct {
	expr       string
	re         *regex
	byDate     bool
	named      bool
	optimistic bool // nur geraten, z. B. „01.avi“
	noAbsolute bool
}

// ExtraKind sagt, woran eine Regel ein Extra erkennt.
type ExtraKind uint8

const (
	ExtraSuffix ExtraKind = iota // „Film-trailer“
	ExtraName                    // „trailer“
	ExtraFolder                  // Ordner „trailers“
)

// ExtraRule ist eine Regel für Extras. Token steht klein geschrieben.
type ExtraRule struct {
	Type  dto.ExtraType
	Kind  ExtraKind
	Token string
	audio bool // sonst Video
}

type stackRule struct {
	re      *regex
	numeric bool
}

type format3DRule struct{ before, token string }

// Default liefert die Regeln des Originals; übersetzt wird nur beim ersten Aufruf.
var Default = sync.OnceValue(newOptions)

func newOptions() *Options {
	o := &Options{
		video: extensions(videoExtensions), audio: extensions(audioExtensions),
		subtitle: extensions(subtitleExtensions), lyric: extensions(lyricExtensions), stub: extensions([]string{".disc"}),
		extras: extraRules, extraFolders: map[string]dto.ExtraType{},
		cleanDates: compileAll(cleanDateTimes), cleanStrings: compileAll(cleanStrings),
		bookParts: compileAll(audioBookParts), bookNames: compileAll(audioBookNames),
		albumPrefixes: albumPrefixes, artistFolders: artistSubfolders,
	}
	for _, r := range extraRules {
		if r.Kind == ExtraFolder {
			o.extraFolders[r.Token] = r.Type
		}
	}
	for i, s := range stackExpressions {
		o.stacks = append(o.stacks, stackRule{mustRegex(s, true), i == 0})
	}
	for _, e := range episodeExpressions {
		e.re = mustRegex(e.expr, true)
		o.episodes = append(o.episodes, &e)
		if e.named {
			o.named = append(o.named, &e)
		}
	}
	for _, s := range multiEpisodeExpressions {
		e := &episodeExpr{expr: s, re: mustRegex(s, true), named: true}
		o.multiEpisodes = append(o.multiEpisodes, e)
		o.named = append(o.named, e)
	}
	return o
}

func compileAll(list []string) []*regex {
	out := make([]*regex, len(list))
	for i, s := range list {
		out[i] = mustRegex(s, true)
	}
	return out
}

func extensions(list []string) map[string]struct{} {
	m := make(map[string]struct{}, len(list))
	for _, e := range list {
		m[e] = struct{}{}
	}
	return m
}

func hasExt(set map[string]struct{}, path string) bool {
	ext := Ext(path)
	if ext == "" || len(ext) > 16 {
		return false
	}
	_, ok := set[strings.ToLower(ext)]
	return ok
}

// IsVideoFile, IsAudioFile, IsSubtitleFile, IsLyricFile und IsStubFile entscheiden allein nach der Endung.
func (o *Options) IsVideoFile(path string) bool    { return hasExt(o.video, path) }
func (o *Options) IsAudioFile(path string) bool    { return hasExt(o.audio, path) }
func (o *Options) IsSubtitleFile(path string) bool { return hasExt(o.subtitle, path) }
func (o *Options) IsLyricFile(path string) bool    { return hasExt(o.lyric, path) }
func (o *Options) IsStubFile(path string) bool     { return hasExt(o.stub, path) }

// ExtraFolderType liefert die Art der Extras, die in einem Ordner dieses Namens liegen (z. B. trailers).
func (o *Options) ExtraFolderType(name string) (dto.ExtraType, bool) {
	t, ok := o.extraFolders[strings.ToLower(name)]
	return t, ok
}

// IsArtistSubfolder meldet Ordner wie „live“ oder „singles“ unterhalb eines Künstlers.
func (o *Options) IsArtistSubfolder(name string) bool {
	for _, f := range o.artistFolders {
		if strings.EqualFold(f, name) {
			return true
		}
	}
	return false
}

var (
	videoExtensions = []string{
		".001", ".3g2", ".3gp", ".amv", ".asf", ".asx", ".avi", ".bin", ".bivx", ".divx", ".dv", ".dvr-ms", ".f4v",
		".fli", ".flv", ".ifo", ".img", ".iso", ".m2t", ".m2ts", ".m2v", ".m4v", ".mkv", ".mk3d", ".mov", ".mp4",
		".mpe", ".mpeg", ".mpg", ".mts", ".mxf", ".nrg", ".nsv", ".nuv", ".ogm", ".ogv", ".pva", ".qt", ".rec",
		".rm", ".rmvb", ".strm", ".svq3", ".tp", ".ts", ".ty", ".viv", ".vob", ".vp3", ".webm", ".wmv", ".wtv",
		".xvid",
	}
	audioExtensions = []string{
		".669", ".3gp", ".aa", ".aac", ".aax", ".ac3", ".act", ".adp", ".adplug", ".adx", ".afc", ".amf", ".aif",
		".aifc", ".aiff", ".alac", ".amr", ".ape", ".ast", ".au", ".awb", ".cda", ".cue", ".dmf", ".dsf", ".dsm",
		".dsp", ".dts", ".dvf", ".eac3", ".ec3", ".far", ".flac", ".gdm", ".gsm", ".gym", ".hps", ".imf", ".it",
		".m15", ".m4a", ".m4b", ".mac", ".med", ".mka", ".mmf", ".mod", ".mogg", ".mp2", ".mp3", ".mpa", ".mpc",
		".mpp", ".mp+", ".msv", ".nmf", ".nsf", ".nsv", ".oga", ".ogg", ".okt", ".opus", ".pls", ".ra", ".rf64",
		".rm", ".s3m", ".sfx", ".shn", ".sid", ".stm", ".strm", ".ult", ".uni", ".vox", ".wav", ".wma", ".wv",
		".xm", ".xsp", ".ymf",
	}
	subtitleExtensions = []string{
		".ass", ".mks", ".sami", ".smi", ".srt", ".ssa", ".sub", ".sup", ".vtt",
	}
	lyricExtensions = []string{".lrc", ".elrc", ".txt"}

	albumPrefixes = []string{
		"cd", "digital media", "disc", "disk", "vol", "volume", "part", "act",
	}
	artistSubfolders = []string{
		"albums", "broadcasts", "bootlegs", "compilations", "dj-mixes", "eps", "live", "mixtapes", "others",
		"remixes", "singles", "soundtracks", "spokenwords", "streets",
	}

	stackExpressions = []string{ // der erste zählt mit Zahlen, der zweite mit Buchstaben
		`^(?<filename>.*?)(?:(?<=[\]\)\}])|[ _.-]+)[\(\[]?(?<parttype>cd|dvd|part|pt|dis[ck])[ _.-]*(?<number>[0-9]+)[\)\]]?(?:\.[^.]+)?$`,
		`^(?<filename>.*?)(?:(?<=[\]\)\}])|[ _.-]+)[\(\[]?(?<parttype>cd|dvd|part|pt|dis[ck])[ _.-]*(?<number>[a-d])[\)\]]?(?:\.[^.]+)?$`,
	}
	cleanDateTimes = []string{
		`(.+[^_\,\.\(\)\[\]\-])[_\.\(\)\[\]\-](19[0-9]{2}|20[0-9]{2})(?![0-9]+|\W[0-9]{2}\W[0-9]{2})([ _\,\.\(\)\[\]\-][^0-9]|).*(19[0-9]{2}|20[0-9]{2})*`,
		`(.+[^_\,\.\(\)\[\]\-])[ _\.\(\)\[\]\-]+(19[0-9]{2}|20[0-9]{2})(?![0-9]+|\W[0-9]{2}\W[0-9]{2})([ _\,\.\(\)\[\]\-][^0-9]|).*(19[0-9]{2}|20[0-9]{2})*`,
	}
	cleanStrings = []string{
		`^\s*(?<cleaned>.+?)[ _\,\.\(\)\[\]\-](3d|sbs|tab|hsbs|htab|mvc|HDR|HDC|UHD|UltraHD|4k|ac3|dts|custom|dc|divx|divx5|dsr|dsrip|dutch|dvd|dvdrip|dvdscr|dvdscreener|screener|dvdivx|cam|fragment|fs|hdtv|hdrip|hdtvrip|internal|limited|multi|subs|ntsc|ogg|ogm|pal|pdtv|proper|repack|rerip|retail|cd[1-9]|r5|bd5|bd|se|svcd|swedish|german|read.nfo|nfofix|unrated|ws|web-dl|telesync|ts|telecine|tc|brrip|bdrip|480p|480i|576p|576i|720p|720i|1080p|1080i|2160p|hrhd|hrhdtv|hddvd|bluray|blu-ray|x264|x265|h264|h265|xvid|xvidvd|xxx|www.www|AAC|DTS)(?=[ _\,\.\(\)\[\]\-]|$)`,
		`^\s*(?<cleaned>.+?)((\s*\[[^\]]+\]\s*)+)(\.[^\s]+)?$`,
		`^\s*(?<cleaned>.+?)\WE[0-9]+(-|~)E?[0-9]+(\W|$)`,
		`^\s*\[[^\]]+\](?!\.\w+$)\s*(?<cleaned>.+)`,
		`^\s*(?<cleaned>.+?)\s+-\s+[0-9]+\s*$`,
		`^\s*(?<cleaned>.+?)(([-._ ](trailer|sample))|-(scene|clip|behindthescenes|deleted|deletedscene|featurette|short|interview|other|extra))$`,
	}
	audioBookParts = []string{
		// Detect specified chapters, like CH 01
		`ch(?:apter)?[\s_-]?(?<chapter>[0-9]+)`,
		// Detect specified parts, like Part 02
		`p(?:ar)?t[\s_-]?(?<part>[0-9]+)`,
		// Chapter is often beginning of filename
		`^(?<chapter>[0-9]+)`,
		// Part if often ending of filename
		`(?<!ch(?:apter) )(?<part>[0-9]+)$`,
		// Sometimes named as 0001_005 (chapter_part)
		`(?<chapter>[0-9]+)_(?<part>[0-9]+)`,
		// Some audiobooks are ripped from cd's, and will be named by disk number.
		`dis(?:c|k)[\s_-]?(?<chapter>[0-9]+)`,
	}
	audioBookNames = []string{
		// Detect year usually in brackets after name Batman (2020)
		`^(?<name>.+?)\s*\(\s*(?<year>[0-9]{4})\s*\)\s*$`,
		`^\s*(?<name>[^ ].*?)\s*$`,
	}

	episodeExpressions = []episodeExpr{
		// *** Begin Kodi Standard Naming
		// <!-- foo.s01.e01, foo.s01_e01, S01E02 foo, S01 - E02 -->
		{expr: `.*(\\|\/)(?<seriesname>((?![Ss]([0-9]+)[][ ._-]*[Ee]([0-9]+))[^\\\/])*)?[Ss](?<seasonnumber>[0-9]+)[][ ._-]*[Ee](?<epnumber>[0-9]+)([^\\/]*)$`, named: true},
		// <!-- foo.ep01, foo.EP_01 -->
		{expr: `[\._ -]()[Ee][Pp]_?([0-9]+)([^\\/]*)$`},
		// <!-- foo.E01., foo.e01. -->
		{expr: `[^\\/]*?()\.?[Ee]([0-9]+)\.([^\\/]*)$`},
		{expr: `(?<year>[0-9]{4})[._ -](?<month>[0-9]{2})[._ -](?<day>[0-9]{2})`, byDate: true},
		{expr: `(?<day>[0-9]{2})[._ -](?<month>[0-9]{2})[._ -](?<year>[0-9]{4})`, byDate: true},
		// This isn't a Kodi naming rule, but the expression below causes false episode numbers for
		// Title Season X Episode X naming schemes.
		// "Series Season X Episode X - Title.avi", "Series S03 E09.avi", "s3 e9 - Title.avi"
		{expr: `.*[\\\/]((?<seriesname>[^\\/]+?)\s)?[Ss](?:eason)?\s*(?<seasonnumber>[0-9]+)\s+[Ee](?:pisode)?\s*(?<epnumber>[0-9]+).*$`, named: true},
		// Not a Kodi rule as well, but the expression below also causes false positives,
		// so we make sure this one gets tested first.
		// "Foo Bar 889"
		// Names carrying an SxxEyy marker are excluded because the Kodi expression above already covers them.
		// Without that guard this expression reads digits out of the title instead, turning
		// "S01E01 1-23-45 [Bluray-1080p]" into episodes 1 through 45.
		{expr: `.*[\\\/](?![Ee]pisode)(?![^\\\/]*[Ss][0-9]+[][ ._-]*[Ee][0-9]+)(?<seriesname>[\w\s]+?)\s(?<epnumber>[0-9]{1,4})(-(?<endingepnumber>[0-9]{2,4}))*[^\\\/x]*$`, named: true},
		{expr: `[\\\/\._ \[\(-]([0-9]+)x([0-9]+(?:(?:[a-i]|\.[1-9])(?![0-9]))?)([^\\\/]*)$`},
		// Not a Kodi rule as well, but below rule also causes false positives for triple-digit episode names
		// [bar] Foo - 1 [baz] special case of below expression to prevent false positives with digits in the series name
		{expr: `.*[\\\/]?.*?(\[.*?\])+.*?(?<seriesname>[-\w\s]+?)[\s_]*-[\s_]*(?<epnumber>[0-9]+).*$`, named: true},
		// "Name - 101.mkv", "Name - 101 [720p].mkv", "Name - 101 (2020).mkv"
		// Handles absolute episode numbers with hyphen delimiter (common in anime)
		// Without brackets (bracketed version handled above)
		{expr: `.*[\\\/](?<seriesname>[^\\\/]+?)[\s_]+-[\s_]+(?<epnumber>[0-9]+)[\s_]*(?:\[.*?\]|\(.*?\))*[\s_]*(?:\.\w+)?$`, named: true},
		// /server/anything_102.mp4
		// /server/james.corden.2017.04.20.anne.hathaway.720p.hdtv.x264-crooks.mkv
		// /server/anything_1996.11.14.mp4
		{expr: `[\\/._ -](?<seriesname>(?![0-9]+[0-9][0-9])([^\\\/_])*)[\\\/._ -](?<seasonnumber>[0-9]+)(?<epnumber>[0-9][0-9](?:(?:[a-i]|\.[1-9])(?![0-9]))?)([._ -][^\\\/]*)$`, named: true, optimistic: true, noAbsolute: true},
		{expr: `[\/._ -]p(?:ar)?t[_. -]()([ivx]+|[0-9]+)([._ -][^\/]*)$`},
		// *** End Kodi Standard Naming
		// "Episode 16", "Episode 16 - Title"
		{expr: `[Ee]pisode (?<epnumber>[0-9]+)(-(?<endingepnumber>[0-9]+))?[^\\\/]*$`, named: true},
		{expr: `.*(\\|\/)[sS]?(?<seasonnumber>[0-9]+)[xX](?<epnumber>[0-9]+)[^\\\/]*$`, named: true},
		{expr: `.*(\\|\/)[sS](?<seasonnumber>[0-9]+)[x,X]?[eE](?<epnumber>[0-9]+)[^\\\/]*$`, named: true},
		{expr: `.*(\\|\/)(?<seriesname>((?![sS]?[0-9]{1,4}[xX][0-9]{1,3})[^\\\/])*)?([sS]?(?<seasonnumber>[0-9]{1,4})[xX](?<epnumber>[0-9]+))[^\\\/]*$`, named: true},
		{expr: `.*(\\|\/)(?<seriesname>[^\\\/]*)[sS](?<seasonnumber>[0-9]{1,4})[xX\.]?[eE](?<epnumber>[0-9]+)[^\\\/]*$`, named: true},
		// "01.avi"
		{expr: `.*[\\\/](?<epnumber>[0-9]+)(-(?<endingepnumber>[0-9]+))*\.\w+$`, named: true, optimistic: true},
		// "1-12 episode title"
		{expr: `([0-9]+)-([0-9]+)`},
		// "01 - blah.avi", "01-blah.avi"
		{expr: `.*(\\|\/)(?<epnumber>[0-9]{1,3})(-(?<endingepnumber>[0-9]{2,3}))*\s?-\s?[^\\\/]*$`, named: true, optimistic: true},
		// "01.blah.avi"
		{expr: `.*(\\|\/)(?<epnumber>[0-9]{1,3})(-(?<endingepnumber>[0-9]{2,3}))*\.[^\\\/]+$`, named: true, optimistic: true},
		// "blah - 01.avi", "blah 2 - 01.avi", "blah - 01 blah.avi", "blah 2 - 01 blah", "blah - 01 - blah.avi", "blah 2 - 01 - blah"
		{expr: `.*[\\\/][^\\\/]* - (?<epnumber>[0-9]{1,3})(-(?<endingepnumber>[0-9]{2,3}))*[^\\\/]*$`, named: true, optimistic: true},
		// "01 episode title.avi"
		{expr: `[Ss]eason[\._ ](?<seasonnumber>[0-9]+)[\\\/](?<epnumber>[0-9]{1,3})([^\\\/]*)$`, named: true, optimistic: true},
		// Series and season only expression
		// "the show/season 1", "the show/s01"
		{expr: `(.*(\\|\/))*(?<seriesname>.+)\/[Ss](eason)?[\. _\-]*(?<seasonnumber>[0-9]+)`, named: true},
		// Series and season only expression
		// "the show S01", "the show season 1"
		{expr: `(.*(\\|\/))*(?<seriesname>.+)[\. _\-]+[sS](eason)?[\. _\-]*(?<seasonnumber>[0-9]+)`, named: true},
		// Anime style expression
		// "[Group][Series Name][21][1080p][FLAC][HASH]"
		// "[Group] Series Name [04][BDRIP]"
		{expr: `(?:\[(?:[^\]]+)\]\s*)?(?<seriesname>\[[^\]]+\]|[^[\]]+)\s*\[(?<epnumber>[0-9]+)\]`, named: true},
	}
	multiEpisodeExpressions = []string{
		`.*(\\|\/)[sS]?(?<seasonnumber>[0-9]{1,4})[xX](?<epnumber>[0-9]{1,3})((-| - )[0-9]{1,4}[eExX](?<endingepnumber>[0-9]{1,3}))+[^\\\/]*$`,
		`.*(\\|\/)[sS]?(?<seasonnumber>[0-9]{1,4})[xX](?<epnumber>[0-9]{1,3})((-| - )[0-9]{1,4}[xX][eE](?<endingepnumber>[0-9]{1,3}))+[^\\\/]*$`,
		`.*(\\|\/)[sS]?(?<seasonnumber>[0-9]{1,4})[xX](?<epnumber>[0-9]{1,3})((-| - )?[xXeE](?<endingepnumber>[0-9]{1,3}))+[^\\\/]*$`,
		`.*(\\|\/)[sS]?(?<seasonnumber>[0-9]{1,4})[xX](?<epnumber>[0-9]{1,3})(-[xE]?[eE]?(?<endingepnumber>[0-9]{1,3}))+[^\\\/]*$`,
		`.*(\\|\/)(?<seriesname>((?![sS]?[0-9]{1,4}[xX][0-9]{1,3})[^\\\/])*)?([sS]?(?<seasonnumber>[0-9]{1,4})[xX](?<epnumber>[0-9]{1,3}))((-| - )[0-9]{1,4}[xXeE](?<endingepnumber>[0-9]{1,3}))+[^\\\/]*$`,
		`.*(\\|\/)(?<seriesname>((?![sS]?[0-9]{1,4}[xX][0-9]{1,3})[^\\\/])*)?([sS]?(?<seasonnumber>[0-9]{1,4})[xX](?<epnumber>[0-9]{1,3}))((-| - )[0-9]{1,4}[xX][eE](?<endingepnumber>[0-9]{1,3}))+[^\\\/]*$`,
		`.*(\\|\/)(?<seriesname>((?![sS]?[0-9]{1,4}[xX][0-9]{1,3})[^\\\/])*)?([sS]?(?<seasonnumber>[0-9]{1,4})[xX](?<epnumber>[0-9]{1,3}))((-| - )?[xXeE](?<endingepnumber>[0-9]{1,3}))+[^\\\/]*$`,
		`.*(\\|\/)(?<seriesname>((?![sS]?[0-9]{1,4}[xX][0-9]{1,3})[^\\\/])*)?([sS]?(?<seasonnumber>[0-9]{1,4})[xX](?<epnumber>[0-9]{1,3}))(-[xX]?[eE]?(?<endingepnumber>[0-9]{1,3}))+[^\\\/]*$`,
		`.*(\\|\/)(?<seriesname>[^\\\/]*)[sS](?<seasonnumber>[0-9]{1,4})[xX\.]?[eE](?<epnumber>[0-9]{1,3})((-| - )?[xXeE](?<endingepnumber>[0-9]{1,3}))+[^\\\/]*$`,
		`.*(\\|\/)(?<seriesname>[^\\\/]*)[sS](?<seasonnumber>[0-9]{1,4})[xX\.]?[eE](?<epnumber>[0-9]{1,3})(-[xX]?[eE]?(?<endingepnumber>[0-9]{1,3}))+[^\\\/]*$`,
	}

	extraRules = []ExtraRule{
		{dto.ExtraTypeTrailer, ExtraFolder, "trailers", false},
		{dto.ExtraTypeThemeVideo, ExtraFolder, "backdrops", false},
		{dto.ExtraTypeThemeSong, ExtraFolder, "theme-music", true},
		{dto.ExtraTypeBehindTheScenes, ExtraFolder, "behind the scenes", false},
		{dto.ExtraTypeDeletedScene, ExtraFolder, "deleted scenes", false},
		{dto.ExtraTypeInterview, ExtraFolder, "interviews", false},
		{dto.ExtraTypeScene, ExtraFolder, "scenes", false},
		{dto.ExtraTypeSample, ExtraFolder, "samples", false},
		{dto.ExtraTypeSample, ExtraFolder, "sample", false},
		{dto.ExtraTypeShort, ExtraFolder, "shorts", false},
		{dto.ExtraTypeFeaturette, ExtraFolder, "featurettes", false},
		{dto.ExtraTypeUnknown, ExtraFolder, "extras", false},
		{dto.ExtraTypeUnknown, ExtraFolder, "extra", false},
		{dto.ExtraTypeUnknown, ExtraFolder, "other", false},
		{dto.ExtraTypeClip, ExtraFolder, "clips", false},
		{dto.ExtraTypeTrailer, ExtraName, "trailer", false},
		{dto.ExtraTypeSample, ExtraName, "sample", false},
		{dto.ExtraTypeThemeSong, ExtraName, "theme", true},
		{dto.ExtraTypeTrailer, ExtraSuffix, "-trailer", false},
		{dto.ExtraTypeTrailer, ExtraSuffix, ".trailer", false},
		{dto.ExtraTypeTrailer, ExtraSuffix, "_trailer", false},
		{dto.ExtraTypeTrailer, ExtraSuffix, "- trailer", false},
		{dto.ExtraTypeSample, ExtraSuffix, "-sample", false},
		{dto.ExtraTypeSample, ExtraSuffix, ".sample", false},
		{dto.ExtraTypeSample, ExtraSuffix, "_sample", false},
		{dto.ExtraTypeSample, ExtraSuffix, "- sample", false},
		{dto.ExtraTypeScene, ExtraSuffix, "-scene", false},
		{dto.ExtraTypeClip, ExtraSuffix, "-clip", false},
		{dto.ExtraTypeInterview, ExtraSuffix, "-interview", false},
		{dto.ExtraTypeBehindTheScenes, ExtraSuffix, "-behindthescenes", false},
		{dto.ExtraTypeDeletedScene, ExtraSuffix, "-deleted", false},
		{dto.ExtraTypeDeletedScene, ExtraSuffix, "-deletedscene", false},
		{dto.ExtraTypeFeaturette, ExtraSuffix, "-featurette", false},
		{dto.ExtraTypeShort, ExtraSuffix, "-short", false},
		{dto.ExtraTypeUnknown, ExtraSuffix, "-extra", false},
		{dto.ExtraTypeUnknown, ExtraSuffix, "-other", false},
	}

	format3DRules = []format3DRule{
		{"3d", "hsbs"}, {"3d", "sbs"}, {"3d", "htab"}, {"3d", "tab"},
		{"", "fsbs"}, {"", "hsbs"}, {"", "sbs"}, {"", "ftab"}, {"", "htab"}, {"", "tab"}, {"", "sbs3d"}, {"", "mvc"},
	}

	stubTypes = [][2]string{
		{"dvd", "dvd"}, {"hddvd", "hddvd"}, {"bluray", "bluray"}, {"brrip", "bluray"}, {"bd25", "bluray"},
		{"bd50", "bluray"}, {"vhs", "vhs"}, {"HDTV", "tv"}, {"PDTV", "tv"}, {"DSR", "tv"},
	}
)
