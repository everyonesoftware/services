using System.Text.Json;
namespace Services.Core;
public sealed record AuthUser(string Id,string Username,string Role);
public sealed record Container {
 public bool OneShot {get;init;}
 public string Id {get;init;}=""; public string Name {get;init;}=""; public string? Project {get;init;} public string? Service {get;init;} public string? Image {get;init;} public string State {get;init;}=""; public string? Health {get;init;} public string? MonitorStatus {get;init;} public string? MonitorReason {get;init;} public int RestartCount {get;init;} public string? StartedAt {get;init;} public int ExitCode {get;init;} public bool OomKilled {get;init;} public string? HealthOutput {get;init;} public string? CurrentDigest {get;init;} public string? ProposedDigest {get;init;} public bool UpdateAvailable {get;init;} public string? UpdateStatus {get;init;} public string? UpdateError {get;init;} public string? UpdateCheckedAt {get;init;}
}
public sealed record Project {
 public string Name {get;init;}=""; public string Status {get;init;}=""; public bool UpdateAvailable {get;init;} public string? UpdateState {get;init;} public Container[] Containers {get;init;}=[];
 public bool NeedsAttention=>Status is not("healthy" or "running")||UpdateState is not null||Containers.Any(c=>c.MonitorStatus is "missing" or "unhealthy" or "stopped" or "restart-loop" or "oom-killed"||c.UpdateError is not null);
 public bool CanUpdate=>UpdateState is null&&Name!="Standalone"&&!string.IsNullOrWhiteSpace(Name)&&Containers.Any(c=>c.UpdateAvailable)&&Containers.Where(c=>c.UpdateAvailable).All(c=>!string.IsNullOrWhiteSpace(c.Service)&&c.Project==Name);
}
public sealed record MonitorSnapshot {
 public bool Connected {get;init;} [System.Text.Json.Serialization.JsonConverter(typeof(OptionalTimestampConverter))] public DateTimeOffset? LastChecked {get;init;} public string? Error {get;init;} public JsonElement[] Incidents {get;init;}=[]; public MonitorEvent[] Events {get;init;}=[];
 public string Health(DateTimeOffset now)=>!Connected?"Disconnected":!string.IsNullOrEmpty(Error)?"Monitoring error":LastChecked is null||now-LastChecked>TimeSpan.FromMinutes(2)?"Stale observation":"Monitoring connected";
}
public sealed record MonitorEvent(string Id,string Project,string Name,string Kind,string Message,string Time);
public sealed record Operation {
 public string Id {get;init;}=""; public string Project {get;init;}=""; public string Action {get;init;}=""; public string State {get;init;}=""; public string? Phase {get;init;} public bool NeedsAttention {get;init;} public string QueuedAt {get;init;}=""; public string[] Messages {get;init;}=[]; public string? Error {get;init;}
 public ProjectUpdateTarget[] UpdateTargets {get;init;}=[];
}
public sealed record LogEntry(string Id,string Timestamp,string ContainerId,string Container,string Stream,string Message) { public int Size=>Id.Length+Timestamp.Length+ContainerId.Length+Container.Length+Message.Length; }
public sealed record LogWarning(string? ContainerId,string Container,string Message);
public sealed record LogPage { public LogEntry[] Entries {get;init;}=[]; public bool HasMore {get;init;} public string? NextCursor {get;init;} public string? NextAfter {get;init;} public bool HasNewer {get;init;} public LogWarning[] Warnings {get;init;}=[]; }
public sealed record LogScope(string Project,string? Container=null,string? Cursor=null,string? After=null);
