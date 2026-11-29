namespace Services.Core;
public sealed record SavedSession(string Origin,string Username,string Token);
public interface ISessionStore {Task<SavedSession?> LoadAsync();Task SaveAsync(SavedSession value);Task ClearAsync();}
/// <summary>Connection replacement commits only after authentication. Session changes fence all pending work.</summary>
public sealed class SessionCoordinator(ISessionStore store):IDisposable
{
 readonly SemaphoreSlim persistence=new(1,1);
 CancellationTokenSource lifetime=new();long generation;
 public ServicesClient? Client {get;private set;}
 public AuthUser? User {get;private set;}
 public bool Restoring {get;private set;}=true;
 public string? RestoreError {get;private set;}
 public event Action? Changed;
 public long Generation=>Interlocked.Read(ref generation);
 public CancellationToken Token=>lifetime.Token;
 void Advance(){Interlocked.Increment(ref generation);lifetime.Cancel();lifetime=new();}
 void Activate(ServicesClient client,AuthUser user){Client?.Dispose();Client=client;User=user;client.Expired+=()=>{if(ReferenceEquals(Client,client))_ = ExpireAsync();};Restoring=false;Changed?.Invoke();}
 async Task ExpireAsync(){Advance();Client?.Dispose();Client=null;User=null;Changed?.Invoke();await persistence.WaitAsync();try{await store.ClearAsync();}finally{persistence.Release();}}
 public async Task SignInAsync(string origin,string username,string password){Advance();long g=Generation;var candidate=new ServicesClient(origin);bool activated=false;try{var user=await candidate.LoginAsync(username,password,Token);if(g!=Generation)throw new OperationCanceledException();var token=candidate.ExportSession()??throw new InvalidDataException("Server did not issue a session.");await persistence.WaitAsync();try{if(g!=Generation)throw new OperationCanceledException();await store.SaveAsync(new(candidate.Origin.GetLeftPart(UriPartial.Authority),user.Username,token));if(g!=Generation){await store.ClearAsync();throw new OperationCanceledException();}Activate(candidate,user);activated=true;}finally{persistence.Release();}}finally{Restoring=false;if(!activated)candidate.Dispose();}}
 public async Task RestoreAsync(){long g=Generation;Restoring=true;Changed?.Invoke();ServicesClient? candidate=null;try{var saved=await store.LoadAsync();if(saved is null||g!=Generation)return;candidate=new(saved.Origin,saved.Token);var user=await candidate.MeAsync(Token);if(g!=Generation)return;Activate(candidate,user);candidate=null;}catch(SessionExpiredException){await persistence.WaitAsync();try{if(g==Generation)await store.ClearAsync();}finally{persistence.Release();}}catch{if(g==Generation)RestoreError="Saved connection could not be reached. Retry or sign in; no server data is available.";}finally{candidate?.Dispose();if(g==Generation){Restoring=false;Changed?.Invoke();}}}
 public async Task PreserveAsync(){await persistence.WaitAsync();try{if(Client is {} client&&User is {} user&&client.ExportSession() is {} token)await store.SaveAsync(new(client.Origin.GetLeftPart(UriPartial.Authority),user.Username,token));}finally{persistence.Release();}}
 public async Task SignOutAsync(){var old=Client;Advance();Client=null;User=null;Restoring=false;RestoreError=null;Changed?.Invoke();await persistence.WaitAsync();try{await store.ClearAsync();}finally{persistence.Release();}if(old is not null){try{await old.LogoutAsync(CancellationToken.None);}catch{}old.Dispose();}}
 public void Dispose(){Advance();Client?.Dispose();Client=null;}
}
