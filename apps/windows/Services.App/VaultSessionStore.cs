using System.Text.Json;
using Services.Core;
using Windows.Security.Credentials;
namespace Services.App;
/// <summary>Only the opaque session is in the Windows credential vault. Public metadata is replaced atomically.</summary>
public sealed class VaultSessionStore:ISessionStore
{
 const string Resource="EveryoneSoftware.Services.Session";
 readonly string directory=Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),"EveryoneSoftware","Services");
 string PathName=>Path.Combine(directory,"connection.json");
 sealed record Preferences(string Origin,string Username,string CredentialId);
 Preferences? Read()=>File.Exists(PathName)?JsonSerializer.Deserialize<Preferences>(File.ReadAllText(PathName)):null;
 public Task<SavedSession?> LoadAsync(){var p=Read();if(p is null)return Task.FromResult<SavedSession?>(null);var c=new PasswordVault().Retrieve(Resource,p.CredentialId);c.RetrievePassword();return Task.FromResult<SavedSession?>(new(p.Origin,p.Username,c.Password));}
 public Task SaveAsync(SavedSession value){ServicesClient.ValidateOrigin(value.Origin);var prior=Read();var vault=new PasswordVault();string id=Guid.NewGuid().ToString("N");var next=new PasswordCredential(Resource,id,value.Token);vault.Add(next);try{Directory.CreateDirectory(directory);string temp=PathName+".new";File.WriteAllText(temp,JsonSerializer.Serialize(new Preferences(value.Origin,value.Username,id)));File.Move(temp,PathName,true);}catch{vault.Remove(next);throw;}if(prior is not null)Remove(vault,prior.CredentialId);return Task.CompletedTask;}
 static void Remove(PasswordVault vault,string id){try{vault.Remove(vault.Retrieve(Resource,id));}catch(System.Runtime.InteropServices.COMException e)when(e.HResult==unchecked((int)0x80070490)){} }
 public Task ClearAsync(){var prior=Read();if(prior is not null)Remove(new PasswordVault(),prior.CredentialId);if(File.Exists(PathName))File.Delete(PathName);return Task.CompletedTask;}
}
