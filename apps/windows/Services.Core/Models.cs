using System.Text.Json;
namespace Services.Core;
public sealed record AuthUser(string Id,string Username,string Role);
public sealed record Container {
 public string Id {get;init;}=""; public string Name {get;init;}=""; public string? Project {get;init;} public string? Service {get;init;} public string? Image {get;init;} public string State {get;init;}=""; public string? Health {get;init;} public string? MonitorStatus {get;init;} public string? MonitorReason {get;init;} public int RestartCount {get;init;} public string? StartedAt {get;init;} public int ExitCode {get;init;} public bool OomKilled {get;init;} public string? HealthOutput {get;init;} public string? CurrentDigest {get;init;} public string? ProposedDigest {get;init;} public bool UpdateAvailable {get;init;} public string? UpdateStatus {get;init;} public string? UpdateError {get;init;} public string? UpdateCheckedAt {get;init;} public JsonElement? UpdatePublication {get;init;}
}
public sealed record Project {
 public string Name {get;init;}=""; public string Status {get;init;}=""; public bool UpdateAvailable {get;init;} public string? UpdateState {get;init;} public Container[] Containers {get;init;}=[];
 public string[] PublisherAttention {get;init;}=[];
 public bool NeedsAttention=>PublisherAttention.Length>0||Status is not("healthy" or "running")||UpdateState is not null||Containers.Any(c=>c.MonitorStatus is "missing" or "unhealthy" or "stopped" or "restart-loop" or "oom-killed"||c.UpdateError is not null);
 public bool CanUpdate=>UpdateState is null&&Name!="Standalone"&&!string.IsNullOrWhiteSpace(Name)&&Containers.Any(c=>c.UpdateAvailable)&&Containers.Where(c=>c.UpdateAvailable).All(c=>!string.IsNullOrWhiteSpace(c.Service)&&c.Project==Name);
 public string ReviewIdentity=>string.Join("\n",Containers.Select(c=>$"{c.Id}|{c.Image}|{c.CurrentDigest}|{c.ProposedDigest}|{c.UpdateAvailable}"));
}
public sealed record MonitorSnapshot {
 public bool Connected {get;init;} [System.Text.Json.Serialization.JsonConverter(typeof(OptionalTimestampConverter))] public DateTimeOffset? LastChecked {get;init;} public string? Error {get;init;} public JsonElement[] Incidents {get;init;}=[]; public MonitorEvent[] Events {get;init;}=[];
 public string Health(DateTimeOffset now)=>!Connected?"Disconnected":!string.IsNullOrEmpty(Error)?"Monitoring error":LastChecked is null||now-LastChecked>TimeSpan.FromMinutes(2)?"Stale observation":"Monitoring connected";
}
public sealed record MonitorEvent(string Id,string Project,string Name,string Kind,string Message,string Time);
public sealed record Operation {
 public string Id {get;init;}=""; public string Project {get;init;}=""; public string Action {get;init;}=""; public string State {get;init;}=""; public string? Phase {get;init;} public bool NeedsAttention {get;init;} public string QueuedAt {get;init;}=""; public string[] Messages {get;init;}=[]; public string? Error {get;init;}
}
public sealed record PublisherStatus { public bool Available {get;init;} public string? Reason {get;init;} public JsonElement Github {get;init;} public PublisherConnection[] Connections {get;init;}=[]; }
public sealed record PublisherConnection {
 public string Id {get;init;}=""; public JsonElement Repository {get;init;} public string ImageRepository {get;init;}=""; public string State {get;init;}=""; public string? Error {get;init;} public bool? Configured {get;init;} public bool? CredentialAvailable {get;init;} public bool RemoteDisablePending {get;init;} public JsonElement? Reconciliation {get;init;} public JsonElement? LastPublication {get;init;} public JsonElement? Deletion {get;init;}
 public string Name=>Repository.TryGetProperty("fullName",out var n)?n.GetString()??Id:Id;
 public string IntegrationHealth=>Reconciliation is {ValueKind:JsonValueKind.Object} r&&r.TryGetProperty("state",out var s)&&s.GetString()!="reconciled"?$"Attention · {s.GetString()}":RemoteDisablePending||Configured==false||CredentialAvailable==false||Deletion is not null?"Attention · setup or removal incomplete":State=="verified"?"Publisher verified":State;
}
public sealed record LogEntry(string Id,string Timestamp,string ContainerId,string Container,string Stream,string Message) { public int Size=>Id.Length+Timestamp.Length+ContainerId.Length+Container.Length+Message.Length; }
public sealed record LogWarning(string? ContainerId,string Container,string Message);
public sealed record LogPage { public LogEntry[] Entries {get;init;}=[]; public bool HasMore {get;init;} public string? NextCursor {get;init;} public string? NextAfter {get;init;} public bool HasNewer {get;init;} public LogWarning[] Warnings {get;init;}=[]; }
public sealed record LogScope(string Project,string? Container=null,string? Cursor=null,string? After=null);
