using System.Net;
using System.Net.Http.Json;
using System.Text.Json;
namespace Services.Core;
public class ApiException(string message,int status):Exception(message) {public int Status {get;}=status;}
public sealed class SessionExpiredException():ApiException("Session expired. Sign in again.",401);
public sealed class LogResetRequiredException():ApiException("Log history rotated or scope changed. Reset logs to continue.",409);
public sealed class MutationUncertainException():Exception("Submission outcome is unconfirmed. Refresh monitoring and Activity before retrying; the server may still be working.");
public sealed class ServicesClient:IDisposable
{
 public Uri Origin {get;}
 readonly HttpClient http;
 readonly CookieContainer cookies=new();
 static readonly JsonSerializerOptions Json=new(JsonSerializerDefaults.Web);
 public event Action? Expired;
 bool expired;
 public static Uri ValidateOrigin(string value) {
  if(!Uri.TryCreate(value,UriKind.Absolute,out var uri)||uri.UserInfo.Length!=0||uri.AbsolutePath!="/"||uri.Query.Length!=0||uri.Fragment.Length!=0||!(uri.Scheme=="https"||uri.Scheme=="http"&&uri.IsLoopback)) throw new ArgumentException("Use an HTTPS server origin without a path, credentials, query or fragment (HTTP is limited to loopback).");
  return new Uri(uri.GetLeftPart(UriPartial.Authority));
 }
 public ServicesClient(string origin,string? session=null) {
  Origin=ValidateOrigin(origin);
  http=new HttpClient(new HttpClientHandler{CookieContainer=cookies,AllowAutoRedirect=false,UseCookies=true}){BaseAddress=Origin,Timeout=TimeSpan.FromSeconds(125)};
  if(session is not null){if(session.Length>512||session.Any(c=>!char.IsAsciiLetterOrDigit(c)&&c!='-'&&c!='_'))throw new ArgumentException("Invalid saved session.");cookies.Add(Origin,new Cookie("services_session",session,"/"));}
 }
 public string? ExportSession()=>expired?null:cookies.GetCookies(Origin)["services_session"]?.Value;
 async Task<T> Request<T>(string path,HttpMethod method,object? body,CancellationToken token,TimeSpan? timeout=null,bool readOnly=false,string? idempotencyKey=null) {
  if(expired)throw new SessionExpiredException();
  using var deadline=CancellationTokenSource.CreateLinkedTokenSource(token);deadline.CancelAfter(timeout??TimeSpan.FromSeconds(20));
  using var request=new HttpRequestMessage(method,path);request.Headers.TryAddWithoutValidation("Origin",Origin.GetLeftPart(UriPartial.Authority));request.Headers.CacheControl=new(){NoCache=true,NoStore=true};
  if(idempotencyKey is not null)request.Headers.Add("Idempotency-Key",idempotencyKey);
  if(body is not null)request.Content=JsonContent.Create(body,options:Json);
  try {
   using var response=await http.SendAsync(request,HttpCompletionOption.ResponseHeadersRead,deadline.Token);
   if(response.StatusCode==HttpStatusCode.Unauthorized){expired=true;foreach(Cookie c in cookies.GetCookies(Origin)) c.Expired=true;Expired?.Invoke();throw new SessionExpiredException();}
   if(!response.IsSuccessStatusCode)throw new ApiException($"Server request failed ({(int)response.StatusCode}).",(int)response.StatusCode);
   if(response.StatusCode==HttpStatusCode.NoContent)return default!;
   // Cap the body before deserialization, including chunked responses.
   await using var stream=await response.Content.ReadAsStreamAsync(deadline.Token);using var buffer=new MemoryStream();byte[] chunk=new byte[16384];int n;
   while((n=await stream.ReadAsync(chunk,deadline.Token))!=0){if(buffer.Length+n>24*1024*1024)throw new InvalidDataException("Server response exceeded safety limit.");buffer.Write(chunk,0,n);}
   return JsonSerializer.Deserialize<T>(buffer.ToArray(),Json)??throw new InvalidDataException("Server response was empty.");
  }catch(OperationCanceledException)when(method!=HttpMethod.Get&&!readOnly){throw new MutationUncertainException();}
  catch(HttpRequestException)when(method!=HttpMethod.Get&&!readOnly){throw new MutationUncertainException();}
 }
 sealed record UserEnvelope(AuthUser User);
 sealed record ProjectsEnvelope(Project[]? Projects);
 sealed record ReviewEnvelope(Project? Project);
 sealed record OperationsEnvelope(Operation[]? Operations);
 public async Task<AuthUser> LoginAsync(string username,string password,CancellationToken token)=>(await Request<UserEnvelope>("/api/auth/login",HttpMethod.Post,new{username,password},token)).User;
 public async Task<AuthUser> MeAsync(CancellationToken token)=>(await Request<UserEnvelope>("/api/auth/me",HttpMethod.Get,null,token)).User;
 public Task LogoutAsync(CancellationToken token)=>Request<JsonElement>("/api/auth/logout",HttpMethod.Post,new{},token);
 public async Task<Project[]> ProjectsAsync(CancellationToken token)=>(await Request<ProjectsEnvelope>("/api/projects",HttpMethod.Get,null,token)).Projects??[];
 public Task<MonitorSnapshot> MonitorAsync(CancellationToken token)=>Request<MonitorSnapshot>("/api/monitor",HttpMethod.Get,null,token);
 public async Task<Operation[]> OperationsAsync(CancellationToken token)=>(await Request<OperationsEnvelope>("/api/operations",HttpMethod.Get,null,token)).Operations??[];
 public Task<PublisherStatus> PublishersAsync(CancellationToken token)=>Request<PublisherStatus>("/api/publishers",HttpMethod.Get,null,token);
 public Task CheckImagesAsync(CancellationToken token)=>Request<JsonElement>("/api/updates/check",HttpMethod.Post,null,token,TimeSpan.FromSeconds(123));
 public async Task<ProjectUpdateReview> ReviewProjectUpdateAsync(Project observed,CancellationToken token)
 {
  string project=observed.Name;
  var review=await Request<ReviewEnvelope>($"/api/projects/{Uri.EscapeDataString(project)}/update-review",HttpMethod.Post,null,token,TimeSpan.FromSeconds(123),readOnly:true);
  return new(this,observed,review?.Project);
 }
 public async Task<Operation> UpdateProjectAsync(ProjectUpdateReview review,CancellationToken token)
 {
  if(expired)throw new SessionExpiredException();
  token.ThrowIfCancellationRequested();
  if(!review.TrySubmit(this))throw new InvalidOperationException("A fresh verified project review is required.");
  try
  {
   var op=await Request<Operation>($"/api/projects/{Uri.EscapeDataString(review.Project)}/update",HttpMethod.Post,
    new{targets=review.Targets},token,idempotencyKey:Guid.NewGuid().ToString("N"));
   if(op is null||string.IsNullOrWhiteSpace(op.Id)||op.Project!=review.Project||op.Action!="update project"||
      op.State is not("queued"or"running"or"complete"or"error")||
      // The approved tuples are unique. Equal length plus set equality rejects duplicates without requiring the same order.
      op.UpdateTargets is not { } targets||targets.Length!=review.Targets.Count||!review.Targets.ToHashSet().SetEquals(targets))
    throw new MutationUncertainException();
   return op;
  }
  catch(Exception e)when(e is JsonException or IOException || e is ApiException{Status:500 or 502 or 503 or 504})
  {throw new MutationUncertainException();}
 }
 public async Task<LogPage> LogsAsync(LogScope scope,CancellationToken token) {
  if(scope.Cursor is not null&&scope.After is not null)throw new ArgumentException("cursor and after are mutually exclusive");
  var query=new List<string>{$"project={Uri.EscapeDataString(scope.Project)}","limit=200"};
  if(scope.Container is not null)query.Add("container="+Uri.EscapeDataString(scope.Container));
  if(scope.Cursor is not null)query.Add("cursor="+Uri.EscapeDataString(scope.Cursor));
  if(scope.After is not null)query.Add("after="+Uri.EscapeDataString(scope.After));
  try {var page=await Request<LogPage>("/api/logs?"+string.Join('&',query),HttpMethod.Get,null,token);if(page.Entries.Any(e=>string.IsNullOrEmpty(e.Id)||e.Stream is not("stdout"or"stderr"or"tty"))||page.Entries.Sum(e=>(long)e.Size)>8*1024*1024)throw new InvalidDataException("Invalid or oversized log page.");return page;}
  catch(ApiException e)when((scope.Cursor is not null||scope.After is not null)&&e.Status is 400 or 409){throw new LogResetRequiredException();}
 }
 public void Dispose()=>http.Dispose();
}
