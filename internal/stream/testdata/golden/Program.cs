// Lässt den Code des Originals über die Fälle aus cases.py laufen: gold <testdata> <fälle.jsonl> <ergebnis.txt>
using System.Globalization;
using System.Net;
using System.Reflection;
using System.Runtime.Loader;
using System.Security.Claims;
using System.Text.Json;
using System.Text.Json.Nodes;
using Emby.Server.Implementations.Library;
using Jellyfin.Api.Helpers;
using Jellyfin.Data;
using Jellyfin.Database.Implementations.Entities;
using Jellyfin.Database.Implementations.Enums;
using Jellyfin.Extensions.Json;
using MediaBrowser.Common.Net;
using MediaBrowser.Controller.Configuration;
using MediaBrowser.Controller.Entities;
using MediaBrowser.Controller.Library;
using MediaBrowser.Controller.MediaEncoding;
using MediaBrowser.Model.Configuration;
using MediaBrowser.Model.Dlna;
using MediaBrowser.Model.Dto;
using MediaBrowser.Model.Entities;
using MediaBrowser.Model.Session;
using Microsoft.Extensions.Logging.Abstractions;

AssemblyLoadContext.Default.Resolving += (c, n) => File.Exists($"/j/{n.Name}.dll") ? c.LoadFromAssemblyPath($"/j/{n.Name}.dll") : null;
CultureInfo.CurrentCulture = CultureInfo.InvariantCulture;
Main2.Run(args);

public class Fake : DispatchProxy
{
    public Func<string, object[], object> F;
    protected override object Invoke(MethodInfo m, object[] a) => F(m.Name, a);
    public static T Make<T>(Func<string, object[], object> f) where T : class { var p = Create<T, Fake>(); ((Fake)(object)p).F = f; return p; }
}

static class Main2
{
    static readonly Guid Item = new("11D229B7-2D48-4B95-9F9B-49F6AB75E613");

    static string S(object o) => o switch
    {
        null => "~", bool b => b ? "1" : "0", double d => d.ToString(CultureInfo.InvariantCulture), float f => f.ToString(CultureInfo.InvariantCulture),
        IEnumerable<string> l => string.Join(",", l), IFormattable f => f.ToString(null, CultureInfo.InvariantCulture), _ => o.ToString() is "" ? "~" : o.ToString()
    };
    static string T(Func<object> f) { try { return S(f()); } catch (Exception) { return "!"; } }

    public static void Run(string[] args)
    {
        var dir = args[0];
        using var w = new StreamWriter(args[2]);
        foreach (var line in File.ReadLines(args[1]))
        {
            var c = JsonNode.Parse(line)!.AsObject();
            string Text(string k, string type) => c[k] is JsonValue v ? File.ReadAllText($"{dir}/{type}-{v.GetValue<string>()}.json") : c[k]!.ToJsonString();
            string ps = Text("p", "DeviceProfile"), ss = Text("s", "MediaSourceInfo");
            var o = c["o"]!.AsObject();
            try { w.WriteLine(Direct(ps, ss, o) + "\t#\t" + Fill(ps, ss, o) + "\t#\t" + Select(ss, o)); } catch (JsonException e) { Console.WriteLine(e.Message); w.WriteLine("X"); }
        }
    }

    static int? I(JsonObject o, string k) => o[k] is null ? null : o[k].GetValue<int>();
    static bool B(JsonObject o, string k) => o[k] is not null && o[k].GetValue<bool>();
    static string Str(JsonObject o, string k) => o[k]?.GetValue<string>();

    static IMediaEncoder Encoder(JsonObject o) => Fake.Make<IMediaEncoder>((n, a) => n switch
    {
        "CanEncodeToAudioCodec" => (Str(o, "encode") ?? "").Split(',').Contains((string)a[0]),
        "CanExtractSubtitles" => B(o, "extract"),
        _ => throw new NotSupportedException(n)
    });

    static string Direct(string ps, string ss, JsonObject o)
    {
        var src = JsonSerializer.Deserialize<MediaSourceInfo>(ss, JsonDefaults.Options);
        var opt = new MediaOptions
        {
            ItemId = Item, DeviceId = "dev 1", MediaSources = [src], Profile = JsonSerializer.Deserialize<DeviceProfile>(ps, JsonDefaults.Options),
            MediaSourceId = src.Id, AudioStreamIndex = I(o, "a"), SubtitleStreamIndex = I(o, "s"), MaxBitrate = I(o, "max"), MaxAudioChannels = I(o, "ch"),
            AllowAudioStreamCopy = !B(o, "noacopy"), AllowVideoStreamCopy = !B(o, "novcopy"), AlwaysBurnInSubtitleWhenTranscoding = B(o, "burn"),
            EnableDirectPlay = !B(o, "nodp"), EnableDirectStream = B(o, "ds"), ForceDirectPlay = B(o, "fdp"), ForceDirectStream = B(o, "fds"),
            Context = B(o, "static") ? EncodingContext.Static : EncodingContext.Streaming, AudioTranscodingBitrate = I(o, "atb"),
        };
        var enc = Encoder(o);
        StreamInfo i;
        try
        {
            var b = new StreamBuilder(enc, NullLogger.Instance);
            i = Str(o, "kind") == "audio" ? b.GetOptimalAudioStream(opt) : b.GetOptimalVideoStream(opt);
        }
        catch (Exception) { return "E"; }
        if (i is null) return "N";
        i.StartPositionTicks = (o["start"]?.GetValue<long>() ?? 0);
        i.PlaySessionId = "sess";
        Func<object>[] f =
        [
            () => i.PlayMethod, () => (int)i.TranscodeReasons, () => i.ToUrl("/x/", "TOK", "&q=1"), () => i.Container, () => i.SubProtocol, () => src.Container,
            () => i.TargetAudioChannels, () => i.TargetAudioBitDepth, () => i.TargetVideoBitDepth, () => i.TargetRefFrames, () => i.TargetVideoLevel,
            () => i.TargetVideoProfile, () => i.TargetVideoRangeType, () => i.TargetAudioSampleRate, () => i.TargetFramerate, () => i.TargetAudioBitrate,
            () => i.TargetVideoBitrate, () => i.TargetTotalBitrate, () => i.TargetSize, () => i.TargetPacketLength, () => i.TargetVideoCodecTag, () => i.TargetTimestamp,
            () => i.IsTargetAnamorphic, () => i.IsTargetInterlaced, () => i.IsTargetAVC, () => i.TargetWidth, () => i.TargetHeight,
            () => i.TargetVideoStreamCount, () => i.TargetAudioStreamCount, () => i.TargetAudioCodec, () => i.TargetVideoCodec, () => i.RunTimeTicks,
            () => string.Join(";", i.GetSubtitleProfiles(enc, true, true, "/b", "TOK").Select(x => $"{x.Index},{x.DeliveryMethod},{x.Format},{x.Url},{S(x.IsExternalUrl)},{x.Name}")),
        ];
        return string.Join('\t', f.Select(T));
    }

    static string Fill(string ps, string ss, JsonObject o)
    {
        var src = JsonSerializer.Deserialize<MediaSourceInfo>(ss, JsonDefaults.Options);
        var user = new User("u", "a", "b");
        user.AddDefaultPermissions();
        user.SetPermission(PermissionKind.EnableAudioPlaybackTranscoding, !B(o, "nopa"));
        user.SetPermission(PermissionKind.EnableVideoPlaybackTranscoding, !B(o, "nopv"));
        user.SetPermission(PermissionKind.EnablePlaybackRemuxing, !B(o, "nopr"));
        user.SetPermission(PermissionKind.ForceRemoteSourceTranscoding, B(o, "force"));
        user.RemoteClientBitrateLimit = I(o, "ulimit");
        var helper = new MediaInfoHelper(
            Fake.Make<IUserManager>((n, a) => user), null, null, Encoder(o),
            Fake.Make<IServerConfigurationManager>((n, a) => new ServerConfiguration { RemoteClientBitrateLimit = I(o, "slimit") ?? 0 }),
            NullLogger<MediaInfoHelper>.Instance, Fake.Make<INetworkManager>((n, a) => B(o, "local")), null, null);
        BaseItem item = Str(o, "kind") switch { "audio" => new MediaBrowser.Controller.Entities.Audio.Audio(), "tv" => new MediaBrowser.Controller.LiveTv.LiveTvChannel(), _ => new MediaBrowser.Controller.Entities.Movies.Movie() };
        item.Id = Item;
        var claims = new ClaimsPrincipal(new ClaimsIdentity([new Claim("Jellyfin-DeviceId", "dev 1"), new Claim("Jellyfin-Token", "TOK")]));
        try
        {
            helper.SetDeviceSpecificData(item, src, JsonSerializer.Deserialize<DeviceProfile>(ps, JsonDefaults.Options), claims, I(o, "max"), (o["start"]?.GetValue<long>() ?? 0),
                B(o, "other") ? "other" : src.Id, I(o, "a"), I(o, "s"), I(o, "ch"), "sess", user.Id, !B(o, "nodp"), !B(o, "nods"), !B(o, "notc"),
                !B(o, "novcopy"), !B(o, "noacopy"), B(o, "burn"), IPAddress.Loopback);
        }
        catch (Exception) { return "E"; }
        return string.Join('\t', new object[]
        {
            src.SupportsDirectPlay, src.SupportsDirectStream, src.SupportsTranscoding, src.TranscodingUrl, src.TranscodingContainer, src.TranscodingSubProtocol,
            src.Container, src.DefaultAudioStreamIndex, src.DefaultSubtitleStreamIndex,
            string.Join(";", src.MediaStreams.Select(x => $"{x.Index},{S(x.DeliveryMethod)},{S(x.DeliveryUrl)},{S(x.IsExternalUrl)}")),
            string.Join(";", src.MediaAttachments.Select(x => x.DeliveryUrl)),
        }.Select(S));
    }

    static string Select(string ss, JsonObject o)
    {
        var src = JsonSerializer.Deserialize<MediaSourceInfo>(ss, JsonDefaults.Options);
        var langs = (Str(o, "langs") ?? "").Split(',', StringSplitOptions.RemoveEmptyEntries);
        var mode = Enum.Parse<SubtitlePlaybackMode>(Str(o, "mode") ?? "Default");
        var alang = Str(o, "alang") ?? "";
        MediaStreamSelector.SetSubtitleStreamScores(src.MediaStreams, langs, mode, alang);
        return T(() => MediaStreamSelector.GetDefaultAudioStreamIndex(src.MediaStreams, langs, B(o, "pda"))) + "\t" +
            T(() => MediaStreamSelector.GetDefaultSubtitleStreamIndex(src.MediaStreams, langs, mode, alang)) + "\t" +
            string.Join(";", src.MediaStreams.Select(x => S(x.Score))) + "\t" +
            string.Join(";", src.MediaStreams.Select(x => $"{x.VideoRange},{x.VideoRangeType},{S(x.ReferenceFrameRate)},{S(x.IsTextSubtitleStream)}"));
    }
}
