// Alle Einstellungen des Servers, beschrieben als Felder. Was hier steht, wertet der Server auch aus.
import { api, badge, button, card, empty, enter, ask, fmt, h, icon, listing, table, toast, href } from './core.js';
import { config, countries, folders, form, languages, mbit, plugin, users } from './form.js';

const bool = (key, label, help, more) => ({ key, label, help, type: 'bool', ...more });
const num = (key, label, help, more) => ({ key, label, help, type: 'number', min: 0, ...more });
const text = (key, label, help, more) => ({ key, label, help, wide: true, ...more });
const pick = (key, label, options, help, more) => ({ key, label, options, help, type: 'select', ...more });
const ldap = '958aad6637844d2ab89aa7b6fab6e25c', sso = '505ce9d1d91642fa86ca673ef241d7df';
const hw = (...l) => (v) => l.includes(v('HardwareAccelerationType'));
const accelerated = (v) => v('HardwareAccelerationType') !== 'none';

// Bei Dekodern ist der gespeicherte Name wichtig, die Beschriftung frei.
const codecs = [['h264', 'H.264'], ['hevc', 'HEVC'], ['mpeg2video', 'MPEG-2'], ['mpeg4', 'MPEG-4'], ['vc1', 'VC-1'], ['vp8', 'VP8'], ['vp9', 'VP9'], ['av1', 'AV1']];

const stats = { load: () => api.get('Instant/Stats/Options'), save: (o) => api.post('Instant/Stats/Options', o) };

export const pages = [
  { id: 'general', name: 'Allgemein', groups: [
    { title: 'Server', fields: [
      text('ServerName', 'Name des Servers', 'So heißt er in den Apps. Leer: Name des Rechners.', { wide: false }),
      pick('UICulture', 'Sprache des Servers', async () => (await api.get('Localization/Options')).map((o) => [o.Value, o.Name]), 'Für Texte, die der Server schreibt, zum Beispiel das Aktivitätsprotokoll.'),
      bool('QuickConnectAvailable', 'Quick Connect', 'Neue Geräte zeigen einen Code, den man auf einem angemeldeten Gerät bestätigt.'),
    ] },
    { title: 'Ordner', fields: [
      { key: 'CachePath', label: 'Cache', help: 'Verkleinerte Bilder und Ähnliches. Leer: Vorgabe.', type: 'path', restart: true },
      { key: 'MetadataPath', label: 'Metadaten', help: 'Heruntergeladene Bilder und Angaben. Leer: Vorgabe.', type: 'path', restart: true },
    ] },
    { title: 'Leistung', fields: [
      num('LibraryScanFanoutConcurrency', 'Parallele Aufgaben beim Scannen', '0 richtet sich nach der Zahl der Prozessorkerne.', { max: 64 }),
      num('LibraryMetadataRefreshConcurrency', 'Parallele Abrufe von Metadaten', '0 richtet sich nach der Zahl der Prozessorkerne.', { max: 64 }),
      num('ParallelImageEncodingLimit', 'Parallel erzeugte Bilder', '0 richtet sich nach der Zahl der Prozessorkerne.', { max: 64 }),
      num('LibraryMonitorDelay', 'Wartezeit der Echtzeitüberwachung', 'So lange muss es in einem Ordner ruhig sein, bevor Änderungen eingelesen werden.', { unit: 'Sek.', min: 1 }),
    ] },
    { title: 'Protokolle und Sitzungen', fields: [
      num('LogFileRetentionDays', 'Protokolldateien aufheben', null, { unit: 'Tage' }),
      num('ActivityLogRetentionDays', 'Aktivitätsprotokoll aufheben', 'Leer: für immer.', { unit: 'Tage', nullable: true }),
      bool('EnableSlowResponseWarning', 'Langsame Antworten protokollieren'),
      num('SlowResponseThresholdMs', 'Als langsam gilt ab', null, { unit: 'ms', show: (v) => v('EnableSlowResponseWarning') }),
      num('InactiveSessionThreshold', 'Pausierte Wiedergaben beenden nach', '0 beendet sie nie.', { unit: 'Min.' }),
      bool('AllowClientLogUpload', 'Apps dürfen Fehlerprotokolle hochladen'),
      bool('EnableLegacyAuthorization', 'Ältere Anmeldeverfahren zulassen', 'Manche ältere Apps und Skripte schicken den Schlüssel in der Adresse oder in eigenen Kopfzeilen.'),
      { key: 'CorsHosts', label: 'Fremde Webseiten mit Zugriff (CORS)', help: 'Eine Adresse je Zeile, * erlaubt alle.', type: 'list', restart: true },
    ] },
  ] },
  { id: 'branding', name: 'Aussehen', sym: 'edit', sources: { branding: { load: () => api.get('System/Configuration/branding'), save: (o) => api.post('System/Configuration/Branding', o) }, web: { load: () => api.get('Instant/Web'), save: (o) => api.post('Instant/Web', o) } }, groups: [
    { title: 'Startseite', fields: [
      { key: 'Home', src: 'web', label: 'Die Adresse des Servers öffnet', help: 'Bei der neuen Oberfläche führen auch Lesezeichen und Links auf /web dorthin. Die Apps für Handy, Fernseher und Computer behalten die gewohnte; im Browser öffnet sie /web/?classic=1. „Nur die neue“ sperrt auch das und blendet den Knopf „Klassische Oberfläche“ in der neuen aus.', type: 'select', options: async () => [['classic', 'Gewohnte Oberfläche'], ...((await api.get('Instant/Web')).Present ? [['app', 'Neue Oberfläche'], ['only', 'Nur die neue Oberfläche']] : [])] },
    ] },
    { title: 'Linkvorschau', fields: [
      { key: 'Description', src: 'web', label: 'Beschreibung', help: 'Steht mit dem Namen des Servers (Allgemein) in der Vorschau, wenn jemand die Adresse in einem Messenger teilt, höchstens 200 Zeichen. Leer: ein kurzer Standardtext. Titel aus der Mediathek kommen darin nie vor.', type: 'area', rows: 2 },
    ], body: preview },
    { title: 'Anmeldeseite', fields: [
      { key: 'LoginDisclaimer', label: 'Hinweis auf der Anmeldeseite', help: 'Darf HTML enthalten, zum Beispiel einen Knopf für die Anmeldung mit SSO.', type: 'area', code: true },
      bool('SplashscreenEnabled', 'Startbild anzeigen', 'Collage oder eigenes Bild hinter der Anmeldung und beim Start der Apps.'),
    ], body: splash },
    { title: 'Mediathek', fields: [{ key: 'CustomCss', label: 'Eigenes CSS', help: 'Gilt für die Web-Oberfläche, nicht für diese Verwaltung.', type: 'area', code: true, rows: 12 }] },
  ] },
  { id: 'playback', name: 'Wiedergabe', sym: 'play', groups: [
    { title: 'Fortsetzen', sub: 'Danach richtet sich auch, was in der Statistik als zu Ende gesehen zählt.', fields: [
      num('MinResumePct', 'Fortsetzen ab', 'Wer vorher aufhört, hat den Titel nicht begonnen.', { unit: '%', max: 100 }),
      num('MaxResumePct', 'Gesehen ab', 'Wer hier oder später aufhört, hat den Titel gesehen.', { unit: '%', min: 1, max: 100 }),
      num('MinResumeDurationSeconds', 'Mindestlänge zum Fortsetzen', 'Kürzere Titel merken sich keine Stelle.', { unit: 'Sek.' }),
      num('MinAudiobookResume', 'Hörbücher: fortsetzen ab', null, { unit: 'Min.' }),
      num('MaxAudiobookResume', 'Hörbücher: gehört, wenn weniger übrig ist als', null, { unit: 'Min.' }),
    ] },
    { title: 'Streaming', fields: [{ key: 'RemoteClientBitrateLimit', label: 'Höchste Datenrate über das Internet', help: 'Je Wiedergabe, für Geräte außerhalb des Heimnetzes. Darüber wird umgewandelt. Je Benutzer lässt sich ein eigener Wert setzen.', ...mbit }] },
  ] },
  { id: 'transcoding', name: 'Umwandlung', sym: 'refresh', sources: { encoding: config('encoding') }, groups: [
    { title: 'Hardwarebeschleunigung', fields: [
      pick('HardwareAccelerationType', 'Verfahren', [['none', 'Keine'], ['amf', 'AMD AMF'], ['nvenc', 'Nvidia NVENC'], ['qsv', 'Intel Quick Sync (QSV)'], ['vaapi', 'VA-API'], ['rkmpp', 'Rockchip MPP'], ['videotoolbox', 'Apple VideoToolbox'], ['v4l2m2m', 'Video4Linux2']], 'Der Treiber und bei Docker das Gerät müssen eingerichtet sein.'),
      text('VaapiDevice', 'VA-API-Gerät', 'Zum Beispiel /dev/dri/renderD128.', { show: hw('vaapi'), wide: false }),
      text('QsvDevice', 'QSV-Gerät', 'Nur bei mehreren Grafikkarten nötig.', { show: hw('qsv'), wide: false }),
      { key: 'HardwareDecodingCodecs', label: 'Dekodieren in Hardware', type: 'checks', options: codecs, show: accelerated },
      bool('EnableDecodingColorDepth10Hevc', 'HEVC mit 10 Bit dekodieren', null, { show: accelerated }),
      bool('EnableDecodingColorDepth10Vp9', 'VP9 mit 10 Bit dekodieren', null, { show: accelerated }),
      bool('EnableDecodingColorDepth10HevcRext', 'HEVC RExt mit 8 und 10 Bit dekodieren', null, { show: accelerated }),
      bool('EnableDecodingColorDepth12HevcRext', 'HEVC RExt mit 12 Bit dekodieren', null, { show: accelerated }),
      bool('EnableEnhancedNvdecDecoder', 'Erweiterter NVDEC-Dekoder', 'Ausschalten, falls es zu Dekodierfehlern kommt.', { show: hw('nvenc') }),
      bool('PreferSystemNativeHwDecoder', 'Dekoder des Betriebssystems bevorzugen', null, { show: hw('qsv') }),
      bool('EnableHardwareEncoding', 'Kodieren in Hardware', null, { show: accelerated }),
      bool('EnableIntelLowPowerH264HwEncoder', 'Intel Low-Power für H.264', 'Braucht unter Linux die HuC-Firmware.', { show: hw('qsv', 'vaapi') }),
      bool('EnableIntelLowPowerHevcHwEncoder', 'Intel Low-Power für HEVC', null, { show: hw('qsv', 'vaapi') }),
    ] },
    { title: 'Formate', sub: 'In H.264 kann immer umgewandelt werden.', fields: [
      bool('AllowHevcEncoding', 'In HEVC umwandeln erlauben', 'Bessere Qualität bei gleicher Datenrate, wenn das Gerät es abspielen kann.'), bool('AllowAv1Encoding', 'In AV1 umwandeln erlauben', 'Nur sinnvoll, wenn die Grafikkarte AV1 kodieren kann.'),
    ] },
    { title: 'HDR auf SDR (Tone-Mapping)', fields: [
      bool('EnableTonemapping', 'Tone-Mapping', 'Rechnet HDR für Bildschirme ohne HDR um, damit die Farben stimmen.'),
      bool('EnableVppTonemapping', 'Tone-Mapping des Intel-Treibers', 'Schneller, aber nur für HDR10.', { show: hw('qsv', 'vaapi') }),
      num('VppTonemappingBrightness', 'Helligkeit', 'Empfohlen: 16', { step: 'any', max: 100, show: (v) => hw('qsv', 'vaapi')(v) && v('EnableVppTonemapping') }), num('VppTonemappingContrast', 'Kontrast', 'Empfohlen: 1', { step: 'any', max: 10, show: (v) => hw('qsv', 'vaapi')(v) && v('EnableVppTonemapping') }),
      bool('EnableVideoToolboxTonemapping', 'Tone-Mapping von VideoToolbox', null, { show: hw('videotoolbox') }),
      pick('TonemappingAlgorithm', 'Verfahren', [['none', 'Keines'], ['clip', 'Clip'], ['linear', 'Linear'], ['gamma', 'Gamma'], ['reinhard', 'Reinhard'], ['hable', 'Hable'], ['mobius', 'Möbius'], ['bt2390', 'BT.2390']], 'Empfohlen: BT.2390', { show: (v) => v('EnableTonemapping') }),
      pick('TonemappingMode', 'Modus', [['auto', 'Automatisch'], ['max', 'MAX'], ['rgb', 'RGB'], ['lum', 'LUM'], ['itp', 'ITP']], 'Bei überstrahlten Stellen RGB versuchen.', { show: (v) => v('EnableTonemapping') }),
      pick('TonemappingRange', 'Farbbereich', [['auto', 'Automatisch'], ['tv', 'TV'], ['pc', 'PC']], null, { show: (v) => v('EnableTonemapping') }),
      num('TonemappingDesat', 'Entsättigung', 'Empfohlen: 0', { step: 'any', show: (v) => v('EnableTonemapping') }), num('TonemappingPeak', 'Spitzenhelligkeit', 'Empfohlen: 100', { step: 'any', show: (v) => v('EnableTonemapping') }),
      num('TonemappingParam', 'Zusätzlicher Wert des Verfahrens', 'Im Allgemeinen 0.', { step: 'any', show: (v) => v('EnableTonemapping') }),
    ] },
    { title: 'Qualität und Leistung', fields: [
      pick('EncodingThreadCount', 'Threads', [[-1, 'Automatisch'], ...Array.from({ length: 16 }, (_, i) => [i + 1, String(i + 1)]), [0, 'Alle']], 'Weniger Threads entlasten den Rechner, die Umwandlung dauert aber länger.'),
      pick('EncoderPreset', 'Voreinstellung', [['auto', 'Automatisch'], ['veryslow', 'veryslow (beste Qualität)'], ['slower', 'slower'], ['slow', 'slow'], ['medium', 'medium'], ['fast', 'fast'], ['faster', 'faster'], ['veryfast', 'veryfast'], ['superfast', 'superfast'], ['ultrafast', 'ultrafast (schnellste)']]),
      num('H264Crf', 'Qualität H.264 (CRF)', 'Kleiner ist besser und größer. Üblich: 23', { max: 51 }), num('H265Crf', 'Qualität HEVC (CRF)', 'Üblich: 28', { max: 51 }),
      pick('DeinterlaceMethod', 'Zeilensprung entfernen', [['yadif', 'YADIF'], ['bwdif', 'BWDIF']]), bool('DeinterlaceDoubleRate', 'Dabei die Bildrate verdoppeln', 'Flüssiger bei Sport und Fernsehaufnahmen, kostet mehr Leistung.'),
      bool('EnableThrottling', 'Umwandlung drosseln', 'Pausiert, sobald genug Vorsprung da ist.'), num('ThrottleDelaySeconds', 'Vorsprung', null, { unit: 'Sek.', show: (v) => v('EnableThrottling') }),
      bool('EnableSegmentDeletion', 'Abgespielte Stücke löschen', 'Hält den Platzbedarf klein. Zurückspulen kann dann etwas dauern.'), num('SegmentKeepSeconds', 'Stücke behalten für', null, { unit: 'Sek.', show: (v) => v('EnableSegmentDeletion') }),
      num('MaxMuxingQueueSize', 'Größe der Muxing-Warteschlange', 'Erhöhen, wenn im Protokoll „Too many packets buffered for output stream“ steht.'),
    ] },
    { title: 'Ton und Untertitel', fields: [
      bool('EnableAudioVbr', 'Variable Datenrate beim Ton'), num('DownMixAudioBoost', 'Lautstärke beim Heruntermischen', '1 lässt sie, wie sie ist.', { step: 'any', min: 0.5, max: 3 }),
      pick('DownMixStereoAlgorithm', 'Mehrkanal auf Stereo', [['None', 'Vorgabe von ffmpeg'], ['Dave750', 'Dave750'], ['NightmodeDialogue', 'Nachtmodus, Dialoge betont'], ['Rfc7845', 'RFC 7845'], ['Ac4', 'AC-4']]),
      pick('HlsAudioSeekStrategy', 'Spulen bei kopiertem Ton', [['TrimCopiedAudio', 'Ton zuschneiden'], ['TranscodeAudio', 'Ton umwandeln']], 'Umwandeln hilft, wenn Bild und Ton nach dem Spulen auseinanderlaufen.'),
      bool('EnableSubtitleExtraction', 'Untertitel während der Wiedergabe herausziehen', 'Vermeidet Umwandlungen, kann auf langsamen Platten aber stocken.'), num('SubtitleExtractionTimeoutMinutes', 'Dabei höchstens warten', null, { unit: 'Min.', min: 1 }),
    ] },
    { title: 'Ordner', fields: [
      { key: 'TranscodingTempPath', label: 'Umgewandelte Dateien', help: 'Vorübergehend, am besten auf einer schnellen Platte mit viel Platz. Leer: Vorgabe.', type: 'path', restart: true },
      { key: 'FallbackFontPath', label: 'Ausweichschriften', help: 'Schriften für Untertitel, denen ihre eigene fehlt.', type: 'path' },
    ] },
  ] },
  { id: 'livetv', name: 'Live-TV', sym: 'tv', sources: { livetv: config('livetv') }, note: ['Tuner und Programmquellen stehen unter ', h('a', { href: 'livetv' }, 'Live-TV'), '.'], groups: [
    { title: 'Aufnahmen', sub: 'Die Ordner erscheinen als eigene Bibliotheken. Aufnehmen darf, wer das Recht „Aufnahmen verwalten“ hat.', fields: [
      { key: 'RecordingPath', label: 'Aufnahmeordner', help: 'Leer: im Datenordner des Servers.', type: 'path' },
      { key: 'MovieRecordingPath', label: 'Eigener Ordner für Filme', help: 'Leer: wie oben.', type: 'path' },
      { key: 'SeriesRecordingPath', label: 'Eigener Ordner für Serien', help: 'Leer: wie oben.', type: 'path' },
      bool('EnableRecordingSubfolders', 'Nach Art in Unterordner sortieren', 'Filme, Serien, Kinder, Sport und Anderes. Gilt nur für den gemeinsamen Ordner.'),
      num('PrePaddingSeconds', 'Vorlauf', 'So viel früher beginnt eine Aufnahme. Bei einzelnen Aufnahmen lässt sich das ändern.', { factor: 60, unit: 'Min.' }),
      num('PostPaddingSeconds', 'Nachlauf', null, { factor: 60, unit: 'Min.' }),
      bool('SaveRecordingNFO', 'Angaben aus dem Programm als NFO-Datei speichern', 'Damit die Aufnahme in der Bibliothek Titel, Folge und Beschreibung hat.'),
      bool('SaveRecordingImages', 'Bilder aus dem Programm dazulegen'),
    ] },
    { title: 'Programm', fields: [num('GuideDays', 'Programm vorhalten für', 'Leer: 7 Tage. Weiter als die Quelle reicht es nie.', { unit: 'Tage', min: 1, max: 14, nullable: true })] },
    { title: 'Nach der Aufnahme', fields: [
      { key: 'RecordingPostProcessor', label: 'Programm starten', help: 'Zum Beispiel eines, das Werbung herausschneidet. Es läuft mit den Rechten des Servers.', type: 'path', files: true },
      text('RecordingPostProcessorArguments', 'Argumente', '{path} steht für die Datei.', { show: (v) => !!v('RecordingPostProcessor') }),
    ] },
  ] },
  { id: 'trickplay', name: 'Trickplay', sym: 'film', groups: [
    { title: 'Vorschaubilder beim Spulen', sub: 'Ob sie erzeugt werden, steht bei den Bibliotheken.', fields: [
      bool('TrickplayOptions.EnableHwAcceleration', 'Dekodieren in Hardware'), bool('TrickplayOptions.EnableHwEncoding', 'Bilder in Hardware kodieren', 'Nur mit QSV, VA-API, VideoToolbox und RKMPP.'),
      bool('TrickplayOptions.EnableKeyFrameOnlyExtraction', 'Nur Schlüsselbilder verwenden', 'Viel schneller, die Bilder sitzen aber weniger genau.'),
      pick('TrickplayOptions.ScanBehavior', 'Während des Scannens', [['NonBlocking', 'Im Hintergrund erzeugen'], ['Blocking', 'Scan wartet darauf']]),
      pick('TrickplayOptions.ProcessPriority', 'Priorität', [['High', 'Hoch'], ['AboveNormal', 'Über normal'], ['Normal', 'Normal'], ['BelowNormal', 'Unter normal'], ['Idle', 'Nur bei Leerlauf']]),
      num('TrickplayOptions.Interval', 'Abstand der Bilder', 'Kleiner ist genauer und braucht mehr Platz.', { unit: 'Sek.', factor: 1000, min: 1 }),
      { key: 'TrickplayOptions.WidthResolutions', label: 'Breite der Bilder', help: 'In Pixeln, mehrere mit Komma getrennt.', type: 'numbers' },
      num('TrickplayOptions.TileWidth', 'Bilder je Zeile einer Kachel', null, { min: 1, max: 50 }), num('TrickplayOptions.TileHeight', 'Zeilen je Kachel', null, { min: 1, max: 50 }),
      num('TrickplayOptions.JpegQuality', 'JPEG-Qualität', null, { max: 100 }), num('TrickplayOptions.Qscale', 'Qualität von ffmpeg', '2 ist die beste, 31 die schlechteste.', { min: 2, max: 31 }), num('TrickplayOptions.ProcessThreads', 'Threads', '0: so viele wie nötig', { max: 64 }),
    ] },
  ] },
  { id: 'metadata', name: 'Metadaten und Anzeige', sym: 'list', sources: { system: config(''), metadata: config('metadata'), nfo: config('xbmcmetadata') }, groups: [
    { title: 'Sprache', sub: 'Vorgabe für alle Bibliotheken; dort lässt sie sich abweichend einstellen.', fields: [pick('PreferredMetadataLanguage', 'Sprache', languages), pick('MetadataCountryCode', 'Land', countries, 'Bestimmt zum Beispiel, welche Altersfreigabe gilt.')] },
    { title: 'Anzeige', fields: [
      bool('EnableFolderView', 'Ordneransicht anbieten', 'Zeigt neben den Bibliotheken auch die einfachen Ordner.'), bool('DisplaySpecialsWithinSeasons', 'Specials in der Staffel zeigen, in der sie liefen'),
      bool('EnableGroupingMoviesIntoCollections', 'Filme zu Sammlungen zusammenfassen'), bool('EnableGroupingShowsIntoCollections', 'Serien zu Sammlungen zusammenfassen'),
      { key: 'UseFileCreationTimeForDateAdded', id: 'UseFileCreationTimeForDateAdded', src: 'metadata', label: 'Als „hinzugefügt“ gilt', type: 'select', options: [[false, 'der Zeitpunkt des Scans'], [true, 'das Datum der Datei']] },
    ] },
    { title: 'Kapitelbilder', fields: [num('DummyChapterDuration', 'Kapitel erzeugen alle', 'Für Videos ohne eigene Kapitel. 0 schaltet es aus.', { unit: 'Sek.' }),
      pick('ChapterImageResolution', 'Auflösung', [['MatchSource', 'Wie das Video'], ['P2160', '2160p'], ['P1440', '1440p'], ['P1080', '1080p'], ['P720', '720p'], ['P480', '480p'], ['P360', '360p'], ['P240', '240p'], ['P144', '144p']])] },
    { title: 'NFO-Dateien', sub: 'Ob sie geschrieben werden, steht bei den Bibliotheken.', fields: [
      { key: 'UserId', src: 'nfo', label: 'Gesehen-Status speichern für', type: 'select', options: () => users('Niemanden') }, bool('SaveImagePathsInNfo', 'Bildpfade in NFO-Dateien schreiben', null, { src: 'nfo' }),
      bool('EnableExtraThumbsDuplication', 'Hintergrundbilder zusätzlich als extrathumbs ablegen', 'Für ältere Kodi-Versionen.', { src: 'nfo' }),
    ] },
    { title: 'Bilder', fields: [pick('ImageSavingConvention', 'Dateinamen für Bilder', [['Legacy', 'folder.jpg'], ['Compatible', 'poster.jpg']], 'Beim Speichern neben den Medien.')] },
    { title: 'Sortieren', sub: 'Was beim Sortieren nach Namen nicht zählt.', fields: [{ key: 'SortRemoveWords', label: 'Wörter am Anfang', type: 'list' }, { key: 'SortRemoveCharacters', label: 'Zeichen, die wegfallen', type: 'list', lines: true }, { key: 'SortReplaceCharacters', label: 'Zeichen, die als Leerzeichen zählen', type: 'list', lines: true }] },
  ] },
  { id: 'network', name: 'Netzwerk', sym: 'link', sources: { network: config('network') }, groups: [
    { title: 'Adresse', sub: 'Diese Angaben gelten nach einem Neustart.', fields: [
      num('InternalHttpPort', 'Port', null, { min: 1, max: 65535, restart: true }), text('BaseUrl', 'Vorsatz', 'Wenn der Server unter einem Unterpfad erreichbar ist, zum Beispiel /jellyfin.', { restart: true, wide: false, placeholder: 'ohne' }),
      { key: 'LocalNetworkAddresses', label: 'Nur auf diesen Adressen lauschen', help: 'Leer: auf allen.', type: 'list', restart: true }, bool('EnableIPv4', 'IPv4', null, { restart: true }), bool('EnableIPv6', 'IPv6', null, { restart: true }),
      bool('IgnoreVirtualInterfaces', 'Virtuelle Anschlüsse übergehen', 'Zum Beispiel die von Docker.', { restart: true }), { key: 'VirtualInterfaceNames', label: 'Namen virtueller Anschlüsse', type: 'list', restart: true, show: (v) => v('IgnoreVirtualInterfaces') },
      bool('AutoDiscovery', 'Im Heimnetz automatisch gefunden werden', 'Über UDP-Port 7359.', { restart: true }),
    ] },
    { title: 'HTTPS', sub: 'Hinter Caddy oder einem anderen Reverse-Proxy nicht nötig.', fields: [
      bool('EnableHttps', 'HTTPS selbst anbieten', null, { restart: true }), num('InternalHttpsPort', 'HTTPS-Port', null, { min: 1, max: 65535, restart: true, show: (v) => v('EnableHttps') }),
      { key: 'CertificatePath', label: 'Zertifikat', help: 'PKCS#12-Datei mit Zertifikat und Schlüssel.', type: 'path', files: true, restart: true, show: (v) => v('EnableHttps') }, { key: 'CertificatePassword', label: 'Passwort des Zertifikats', type: 'secret', restart: true, show: (v) => v('EnableHttps') },
    ] },
    { title: 'Reverse-Proxy und Heimnetz', fields: [
      { key: 'KnownProxies', label: 'Bekannte Proxys', help: 'Adressen, deren Angaben zur Herkunft einer Anfrage der Server glaubt. Ohne sie gelten alle Zugriffe als solche des Proxys.', type: 'list', restart: true, placeholder: '127.0.0.1' },
      { key: 'LocalNetworkSubnets', label: 'Heimnetz', help: 'Geräte daraus gelten nicht als „über das Internet“. Leer: die üblichen privaten Netze.', type: 'list', restart: true, placeholder: '192.168.0.0/16' },
      bool('EnablePublishedServerUriByRequest', 'Adresse aus der Anfrage übernehmen', 'Der Server nennt sich so, wie er angesprochen wurde.', { restart: true }),
      { key: 'PublishedServerUriBySubnet', label: 'Bekanntgegebene Adressen', help: 'Eine Zuordnung je Zeile, zum Beispiel external=https://media.example.org oder 192.168.1.0/24=http://192.168.1.5:8096.', type: 'list', lines: true, restart: true },
    ] },
    { title: 'Zugriff aus dem Internet', fields: [bool('EnableRemoteAccess', 'Erlauben', 'Ausgeschaltet kommen nur noch Geräte aus dem Heimnetz herein.'), { key: 'RemoteIPFilter', label: 'Liste von Adressen oder Netzen', type: 'list', show: (v) => v('EnableRemoteAccess') },
      { key: 'IsRemoteIPFilterBlacklist', label: 'Diese Liste', type: 'select', options: [[false, 'ist erlaubt, alles andere gesperrt'], [true, 'ist gesperrt, alles andere erlaubt']], show: (v) => v('EnableRemoteAccess') && v('RemoteIPFilter').length > 0 }] },
  ] },
  { id: 'providers', name: 'Anbieter', sym: 'download', note: 'Diese Angaben wirken nach einem Neustart. Welche Anbieter eine Bibliothek benutzt, steht bei der Bibliothek.',
    sources: { tmdb: plugin('b8715ed16c4745289ad3f72deb539cd4'), omdb: plugin('a628c0dafac54c7e9d1a7134223f14c8'), mb: plugin('8c95c4d2e50c4fb0a4f36c06ff0f9a1a'), lb: plugin('a5b2e8c19d4f4a3b8c7e6f1a2b3c4d5e'), adb: plugin('a629c0dafac54c7e931a7174223f14c8') }, groups: [
      { title: 'TheMovieDb', fields: [
        { key: 'TmdbApiKey', label: 'Eigener API-Schlüssel', help: 'Leer: der mitgelieferte.', type: 'secret' }, bool('IncludeAdult', 'Inhalte für Erwachsene in der Suche'), bool('ExcludeTagsSeries', 'Keine Schlagwörter für Serien'), bool('ExcludeTagsMovies', 'Keine Schlagwörter für Filme'), bool('ImportSeasonName', 'Namen der Staffeln übernehmen'),
        num('MaxCastMembers', 'Darsteller je Titel', null, { max: 500 }), num('MaxCrewMembers', 'Stabmitglieder je Titel', null, { max: 500 }), bool('HideMissingCastMembers', 'Darsteller ohne Bild weglassen'), bool('HideMissingCrewMembers', 'Stabmitglieder ohne Bild weglassen'),
        ...[['PosterSize', 'Poster', 'PosterSizes'], ['BackdropSize', 'Hintergründe', 'BackdropSizes'], ['LogoSize', 'Logos', 'LogoSizes'], ['ProfileSize', 'Personen', 'ProfileSizes'], ['StillSize', 'Szenenbilder', 'StillSizes']].map(([k, n, l]) => pick(k, 'Größe: ' + n, async () => [['', 'Original'], ...((await sizes())[l] ?? []).filter((x) => x !== 'original').map((x) => [x, x])], null, { write: (o, v) => { if (v) o[k] = v; else delete o[k]; }, read: (o) => (o[k] === 'original' ? '' : o[k] ?? '') })),
        num('SimilarItemsCacheDays', 'Ähnliche Titel merken', null, { unit: 'Tage', id: 'tmdbSimilar' }),
      ] },
      { title: 'OMDb', fields: [bool('CastAndCrew', 'Auch Darsteller und Stab übernehmen', null, { src: 'omdb' })] },
      { title: 'MusicBrainz', fields: [text('Server', 'Server', null, { src: 'mb', type: 'url' }), num('RateLimit', 'Abstand der Anfragen', 'Beim öffentlichen Server mindestens 1.', { src: 'mb', step: 'any', unit: 'Sek.' }), bool('ReplaceArtistName', 'Namen der Interpreten ersetzen', null, { src: 'mb' })] },
      { title: 'ListenBrainz', fields: [text('LabsServer', 'Server', null, { src: 'lb', type: 'url' }), num('RateLimit', 'Abstand der Anfragen', null, { src: 'lb', step: 'any', unit: 'Sek.', id: 'lbRate' }), num('SimilarItemsCacheDays', 'Ähnliche Interpreten merken', null, { src: 'lb', unit: 'Tage', id: 'lbSimilar' })] },
      { title: 'AudioDB', fields: [bool('ReplaceAlbumName', 'Namen der Alben ersetzen', null, { src: 'adb' })] },
    ] },
  { id: 'ldap', name: 'LDAP', sym: 'users', run: ldapPage, sources: { ldap: plugin(ldap) }, groups: [
    { title: 'Verzeichnis', fields: [
      text('LdapServer', 'Server', 'Mehrere mit Leerzeichen getrennt: Antwortet einer nicht, kommt der nächste dran.', { placeholder: 'ldap.example.org' }), num('LdapPort', 'Port', '389 oder, mit TLS von Anfang an, 636.', { min: 1, max: 65535 }), bool('UseSsl', 'TLS von Anfang an (LDAPS)'), bool('UseStartTls', 'StartTLS'),
      bool('SkipSslVerify', 'Zertifikat nicht prüfen', 'Nur zum Ausprobieren: Passwörter könnten mitgelesen werden.'), { key: 'LdapRootCaPath', label: 'Eigene Zertifizierungsstelle', type: 'path', files: true }, { key: 'LdapClientCertPath', label: 'Client-Zertifikat', type: 'path', files: true }, { key: 'LdapClientKeyPath', label: 'Schlüssel dazu', type: 'path', files: true },
      text('LdapBindUser', 'Dienstkonto', 'DN eines Kontos, das im Verzeichnis suchen darf. Leer: anonym.'), { key: 'LdapBindPassword', label: 'Passwort des Dienstkontos', type: 'secret' }, text('LdapBaseDn', 'Suchbasis', null, { placeholder: 'dc=example,dc=org' }),
    ] },
    { title: 'Benutzer', fields: [
      text('LdapSearchFilter', 'Filter für Benutzer', 'Wer sich anmelden darf.', { placeholder: '(memberOf=cn=jellyfin,ou=groups,dc=example,dc=org)' }), text('LdapSearchAttributes', 'Anmelden mit', 'Attribute, die als Anmeldename gelten, mit Komma getrennt.', { placeholder: 'uid, cn, mail' }), text('LdapUidAttribute', 'Eindeutige Kennung', null, { wide: false, placeholder: 'uid' }), text('LdapUsernameAttribute', 'Attribut mit dem Namen', null, { wide: false, placeholder: 'cn' }),
      text('LdapAdminBaseDn', 'Suchbasis für Administratoren', 'Leer: dieselbe.'), text('LdapAdminFilter', 'Filter für Administratoren', 'Leer oder _disabled_: LDAP ändert Verwaltungsrechte nicht.'), bool('EnableLdapAdminFilterMemberUid', 'Filter für Administratoren sucht die Gruppe, nicht den Benutzer', 'Für Verzeichnisse mit memberUid.'),
      bool('CreateUsersFromLdap', 'Benutzer beim ersten Anmelden anlegen'), bool('EnableAllFolders', 'Neue Benutzer sehen alle Bibliotheken', null, { show: (v) => v('CreateUsersFromLdap') }), { key: 'EnabledFolders', label: 'Sonst diese', type: 'checks', options: folders, show: (v) => v('CreateUsersFromLdap') && !v('EnableAllFolders') },
    ] },
    { title: 'Passwort und Bild', fields: [bool('AllowPassChange', 'Passwort im Verzeichnis ändern dürfen'), text('LdapPasswordAttribute', 'Attribut des Passworts', null, { wide: false, show: (v) => v('AllowPassChange') }), text('PasswordResetUrl', 'Seite zum Zurücksetzen', 'Erscheint, wenn jemand sein Passwort vergessen hat.', { type: 'url' }),
      bool('EnableLdapProfileImageSync', 'Profilbilder übernehmen'), text('LdapProfileImageAttribute', 'Attribut des Bildes', null, { wide: false, placeholder: 'jpegphoto', show: (v) => v('EnableLdapProfileImageSync') }), pick('LdapProfileImageFormat', 'Es enthält', [['Default', 'selbst erkennen'], ['Binary', 'das Bild'], ['Base64', 'das Bild als Base64'], ['Url', 'eine Adresse']], null, { show: (v) => v('EnableLdapProfileImageSync') }), bool('RemoveImagesNotInLdap', 'Bilder entfernen, die es dort nicht gibt', null, { show: (v) => v('EnableLdapProfileImageSync') })] },
  ] },
  { id: 'sso', name: 'SSO (OpenID)', sym: 'key', run: ssoPage },
  { id: 'stats', name: 'Statistik', sym: 'chart', sources: { stats }, groups: [
    { title: 'Aufzeichnung', sub: 'Festgehalten wird, wer was wann wie lange auf welchem Gerät gesehen hat. Einsehen können es nur Administratoren.', fields: [
      bool('Enabled', 'Wiedergaben aufzeichnen'), num('KeepDays', 'Aufheben', 'Ältere Einträge werden gelöscht. Leer: für immer.', { unit: 'Tage', zero: 'für immer' }), { key: 'ExcludedUsers', label: 'Nicht aufzeichnen bei', type: 'checks', options: () => users() },
    ] },
    { title: 'Löschen', body: () => h('p', {}, button('Gesamte Statistik löschen', async () => {
      if (!await ask('Gesamte Statistik löschen?', 'Alle aufgezeichneten Wiedergaben werden gelöscht, auch die übernommenen. Der Gesehen-Status in der Mediathek bleibt.\nDas lässt sich nicht rückgängig machen.', { ok: 'Löschen', danger: true, type: 'löschen' })) return;
      await api.del('Instant/Stats/History');
      toast('Die Statistik ist leer.');
    }, { kind: 'danger', sym: 'trash' })) },
  ] },
];

let sizeList;
const sizes = () => (sizeList ??= api.get('Tmdb/ClientConfiguration').catch(() => ({})));

// Das Bild zeichnet der Server aus Name, Beschreibung und, falls eingeschaltet, dem Startbild.
function preview() {
  const img = h('img', { class: 'share-card', alt: 'Bild der Linkvorschau', width: 1200, height: 630, loading: 'lazy', src: `../app/og.jpg?${Date.now()}` });
  img.addEventListener('error', () => box.remove());
  const box = h('figure', { class: 'share' }, img, h('figcaption', { class: 'muted' }, 'So sieht das Bild zurzeit aus, nach dem Speichern neu laden.'));
  return box;
}

function splash() {
  const file = h('input', { type: 'file', accept: 'image/png,image/jpeg,image/webp', class: 'offscreen', tabindex: -1, 'aria-label': 'Startbild', onchange: async () => {
    const f = file.files[0];
    if (!f) return;
    try { // Der Server erwartet das Bild als Base64-Text
      const data = await new Promise((ok, no) => { const r = new FileReader(); r.onload = () => ok(r.result); r.onerror = () => no(r.error); r.readAsDataURL(f); });
      await api.send('Branding/Splashscreen', data.slice(data.indexOf(',') + 1), f.type);
      toast('Das Startbild ist gespeichert.');
    } catch (e) { toast(e.message, 'bad'); }
    file.value = '';
  } });
  return h('p', { class: 'actions', style: { 'margin-top': '.8rem' } }, file, button('Eigenes Startbild wählen', () => file.click(), { sym: 'download' }), button('Eigenes Bild entfernen', async () => { await api.del('Branding/Splashscreen'); toast('Es gilt wieder die Collage.'); }, { kind: 'ghost' }), h('a', { href: href('Branding/Splashscreen'), target: '_blank', rel: 'noopener' }, 'Ansehen'));
}

// ---- LDAP: nach dem Speichern prüfen ----

async function ldapPage(ctx, page) {
  const result = h('div', { role: 'status' });
  let f;
  const test = (path, make, draw) => async () => {
    if (f.dirty() && !await f.saveAll()) return;
    const c = await api.get(`Plugins/${ldap}/Configuration`);
    const body = await make(c);
    if (!body) return;
    let r;
    try { r = await api.post('Ldap/' + path, body); } catch (e) { r = { Error: e.message }; }
    result.replaceChildren(...draw(r));
  };
  const note = (kind, ...t) => h('div', { class: 'note ' + kind, style: { margin: '1rem 0 0' } }, icon(kind === 'bad' ? 'warn' : 'check'), h('div', {}, t));
  const steps = { Connect: 'Verbindung', StartTls: 'StartTLS', Bind: 'Dienstkonto', BaseSearch: 'Suchbasis' };
  const box = card('Prüfen', { sub: 'Speichert zuerst, was geändert ist.', actions: [
    button('Verbindung', test('TestServerBind', (c) => c, (r) => [note(r.Error ? 'bad' : '', Object.entries(steps).filter(([k]) => r[k]).map(([k, n]) => h('div', {}, n + ': ', r[k] === 'Testing...' ? 'fehlgeschlagen' : r[k] === 'Success' ? 'in Ordnung' : r[k] === 'Anonymous' ? 'anonym' : r[k].replace(/^Found (\d+) Entities$/, '$1 Einträge gefunden'))), r.Error)])),
    button('Filter', test('TestLdapFilters', (c) => c, (r) => [r.Error ? note('bad', r.Error) : note(r.IsSubset ? '' : 'bad', `${fmt.count(r.Users, 'Benutzer', 'Benutzer')} und ${fmt.count(r.Admins, 'Administrator', 'Administratoren')} gefunden. `, r.IsSubset ? '' : 'Nicht alle Administratoren kommen durch den Filter für Benutzer, sie könnten sich nicht anmelden.')])),
    button('Benutzer suchen', test('LdapUserSearch', async (c) => { const n = await enter('Benutzer suchen', 'Anmeldename', '', { ok: 'Suchen' }); return n && { LdapSearchAttributes: c.LdapSearchAttributes, TestSearchUsername: n }; }, (r) => [r.Error ? note('bad', r.Error) : r.LocatedDn ? note('', 'Gefunden: ', r.LocatedDn) : note('bad', 'Nicht gefunden.')])),
  ] }, result);
  f = await form(ctx, page);
  f.prepend(box);
  return f;
}

// ---- SSO: mehrere Anbieter ----

async function ssoPage(ctx) {
  const name = ctx.rest[1], source = plugin(sso);
  if (!name) {
    const c = await source.load(), l = Object.entries(c.OidConfigs ?? {});
    return h('div', { class: 'spaced' }, card('OpenID-Anbieter', { sub: 'Anmelden mit dem Konto eines anderen Dienstes, zum Beispiel Keycloak oder Authentik.', actions: button('Anbieter hinzufügen', async () => {
      const n = await enter('Anbieter hinzufügen', 'Name', '', { ok: 'Weiter', help: 'Er steht in der Adresse, auf die der Anbieter zurückleitet. Buchstaben, Ziffern und Bindestriche.' });
      if (!n) return;
      if (!/^[\w.-]+$/.test(n)) throw new Error('Der Name darf nur Buchstaben, Ziffern, Punkte und Bindestriche enthalten.');
      const f = await source.load();
      if (f.OidConfigs?.[n]) throw new Error('Diesen Namen gibt es schon.');
      (f.OidConfigs ??= {})[n] = { Enabled: false, EnableAuthorization: true, EnableAllFolders: true, NewPath: true, CanonicalLinks: {} };
      await source.save(f);
      ctx.go('settings/sso/' + encodeURIComponent(n));
    }, { sym: 'plus' }) }, listing(ctx, {
      rows: l, search: 'Anbieter suchen', text: ([n, p]) => n + ' ' + (p.OidEndpoint ?? ''), none: 'Noch kein Anbieter', frame: (...x) => h('div', {}, ...x), cards: true, sorts: [['name', 'Nach Name', ([a], [b]) => a.localeCompare(b, 'de', { numeric: true })]],
      filters: [{ key: 'state', name: 'Stand', options: [['', 'Ein- oder ausgeschaltet'], ['on', 'Eingeschaltet'], ['off', 'Aus']], test: ([, p], v) => !!p.Enabled === (v === 'on') }],
      draw: (l) => h('ul', { class: 'rows' }, l.map(([n, p]) => h('li', {}, h('div', {}, h('a', { href: 'settings/sso/' + encodeURIComponent(n) }, n), h('small', {}, p.OidEndpoint || 'noch keine Adresse')), badge(p.Enabled ? 'eingeschaltet' : 'aus', p.Enabled ? 'good' : ''), icon('right')))),
    }).el),
    Object.keys(c.SamlConfigs ?? {}).length > 0 && h('div', { class: 'note warn' }, icon('warn'), h('div', {}, 'Es sind SAML-Anbieter eingetragen. Sie bleiben gespeichert, anmelden kann man sich damit an diesem Server nicht.')),
    card('Knopf auf der Anmeldeseite', {}, h('p', {}, 'Der Verweis zur Anmeldung kommt in den ', h('a', { href: 'settings/branding#LoginDisclaimer' }, 'Hinweis auf der Anmeldeseite'), ', für jeden Anbieter einer:'), h('pre', { style: { 'margin-top': '.6rem' } }, l.map(([n]) => `<a class="raised emby-button" href="${href('sso/OID/start/' + encodeURIComponent(n)).pathname}">Anmelden mit ${n}</a>`).join('\n') || '<a class="raised emby-button" href="/sso/OID/start/NAME">Anmelden mit NAME</a>')));
  }
  const known = await source.load();
  if (!known.OidConfigs?.[name]) return empty('Diesen Anbieter gibt es nicht.', null, h('a', { href: 'settings/sso' }, 'Alle Anbieter'));
  const at = (k) => ({ read: (o) => o.OidConfigs[name][k], write: (o, v) => { if (v === '' || v === null) delete o.OidConfigs[name][k]; else o.OidConfigs[name][k] = v; } });
  const dirs = await folders();
  const spec = { sources: { sso: source }, groups: [
    { title: name, actions: () => button('Entfernen', async () => {
      if (!await ask('Anbieter entfernen?', `Mit „${name}“ kann sich danach niemand mehr anmelden. Die Benutzer bleiben, ihre Verknüpfung geht verloren.`, { ok: 'Entfernen', danger: true })) return;
      const f = await source.load();
      delete f.OidConfigs[name];
      await source.save(f);
      ctx.guard = null;
      ctx.go('settings/sso');
    }, { kind: 'danger', sym: 'trash' }), fields: [
      bool('Enabled', 'Eingeschaltet'), text('OidEndpoint', 'Adresse des Anbieters', 'Mit oder ohne /.well-known/openid-configuration.', { type: 'url' }), text('OidClientId', 'Client-ID'), { key: 'OidSecret', label: 'Client-Geheimnis', type: 'secret' }, { key: 'OidScopes', label: 'Zusätzliche Bereiche (Scopes)', help: 'openid und profile sind immer dabei.', type: 'list' },
    ], body: () => h('p', { style: { 'margin-top': '.8rem' } }, 'Beim Anbieter als Rückleitung eintragen: ', h('code', {}, href(`sso/OID/redirect/${encodeURIComponent(name)}`).href)) },
    { title: 'Rechte', fields: [
      bool('EnableAuthorization', 'Rechte bei jeder Anmeldung setzen', 'Sonst bleiben die Rechte, wie sie hier im Benutzer stehen.'), text('RoleClaim', 'Feld mit den Rollen', 'Verschachteltes mit Punkt, zum Beispiel realm_access.roles.', { wide: false }), { key: 'Roles', label: 'Anmelden dürfen', help: 'Rollen, eine je Zeile. Leer: alle.', type: 'list', lines: true }, { key: 'AdminRoles', label: 'Administratoren sind', type: 'list', lines: true, show: (v) => v('EnableAuthorization') },
      bool('EnableAllFolders', 'Alle Bibliotheken', null, { show: (v) => v('EnableAuthorization') }), { key: 'EnabledFolders', label: 'Sonst diese', type: 'checks', options: dirs, show: (v) => v('EnableAuthorization') && !v('EnableAllFolders') },
      bool('EnableFolderRoles', 'Bibliotheken nach Rolle', null, { show: (v) => v('EnableAuthorization') && !v('EnableAllFolders') }),
      { key: 'FolderRoleMapping', label: 'Zuordnung', help: 'Je Zeile: Rolle = Bibliothek, Bibliothek', type: 'list', lines: true, show: (v) => v('EnableAuthorization') && !v('EnableAllFolders') && v('EnableFolderRoles'),
        read: (o) => (o.OidConfigs[name].FolderRoleMapping ?? []).map((m) => `${m.Role} = ${(m.Folders ?? []).map((f) => dirs.find(([id]) => id === f)?.[1] ?? f).join(', ')}`),
        write: (o, l) => { o.OidConfigs[name].FolderRoleMapping = l.map((x) => { const [r, ...f] = x.split('='); return { Role: r.trim(), Folders: f.join('=').split(',').map((n) => n.trim()).filter(Boolean).map((n) => dirs.find(([, t]) => t === n)?.[0] ?? n) }; }); } },
    ] },
    { title: 'Feinheiten', fields: [
      text('DefaultUsernameClaim', 'Feld mit dem Benutzernamen', 'Leer: preferred_username.', { wide: false }), text('AvatarUrlFormat', 'Adresse des Profilbildes', 'Zum Beispiel @{picture}.', { wide: false }), pick('SchemeOverride', 'Rückleitung über', [['', 'wie angefragt'], ['https', 'https'], ['http', 'http']], 'Wenn der Server hinter einem Proxy steht und http meldet.'), num('PortOverride', 'Port der Rückleitung', null, { nullable: true, max: 65535 }),
      bool('DisableHttps', 'Anbieter ohne HTTPS zulassen', 'Nur zum Ausprobieren.'), bool('DisablePushedAuthorization', 'Pushed Authorization nicht verwenden'), bool('DoNotValidateIssuerName', 'Aussteller nicht prüfen'), bool('DoNotValidateEndpoints', 'Adressen des Anbieters nicht prüfen'), bool('DoNotLoadProfile', 'Profil nicht zusätzlich abrufen'),
    ] },
  ] };
  for (const g of spec.groups) for (const f of g.fields) if (!f.read) Object.assign(f, at(f.key));
  return h('div', { class: 'spaced' }, h('a', { class: 'back', href: 'settings/sso' }, icon('right'), 'Alle Anbieter'), await form(ctx, spec));
}

export const index = () => pages.flatMap((p) => (p.groups ?? []).flatMap((g) => (g.fields ?? []).map((f) => ({ name: f.label, sub: p.name + (g.title && g.title !== p.name ? ' › ' + g.title : ''), more: [f.key, f.help].join(' '), sym: 'gear', to: `settings/${p.id}#${f.id ?? f.key}` }))));

export default async function (ctx) {
  const p = pages.find((x) => x.id === (ctx.rest[0] ?? 'general'));
  if (!p) return empty('Diese Einstellungen gibt es nicht.');
  ctx.title(p.name);
  const spec = { sources: { system: config('') }, ...p, groups: p.groups?.map((g) => ({ ...g, fields: g.fields?.map((f) => ({ ...f })) })) };
  const body = p.run ? await p.run(ctx, spec) : await form(ctx, spec);
  return h('div', { class: 'with-nav' }, h('nav', { class: 'subnav', 'aria-label': 'Einstellungen' }, pages.map((x) => h('a', { href: 'settings/' + x.id, 'aria-current': x === p ? 'page' : null }, icon(x.sym ?? 'gear'), h('span', {}, x.name)))),
    h('div', {}, p.note && h('div', { class: 'note' }, icon('info'), h('div', {}, p.note)), body));
}
