using System.Reflection;
using System.Text.Json;
using Microsoft.UI;
using Microsoft.UI.Xaml;
using Microsoft.UI.Xaml.Controls;
using Microsoft.UI.Xaml.Controls.Primitives;
using Microsoft.UI.Xaml.Markup;
using Microsoft.UI.Xaml.Media;
using Services.Core;
namespace Services.App;
public sealed class MainWindow:Window
{
 readonly FrameworkElement root;
 readonly SessionCoordinator session=new(new VaultSessionStore());
 readonly SemaphoreSlim requests=new(1,1);
 readonly Microsoft.UI.Dispatching.DispatcherQueueTimer timer;
 readonly WindowsUpdatesPanel updates;
 readonly LogBuffer logs=new();
 CancellationTokenSource logLifetime=new();
 ServicesClient? displayedClient;
 Project[] projects=[];MonitorSnapshot? monitor;Operation[] operations=[];PublisherStatus? publishers;string? publisherError;
 bool programmaticLogScroll;int logScrollRevision;double lastLogOffset;
 Project? selected;string? selectedContainer;string page="Monitor",filter="all";
 LogPage? logPage;bool busy,healthySnapshot,uncertain,closed,logBusy;
 T Find<T>(string name)where T:class=>(T)root.FindName(name);
 void Show(string name,bool value)=>Find<UIElement>(name).Visibility=value?Visibility.Visible:Visibility.Collapsed;
 public MainWindow(){Title="Services";using var stream=Assembly.GetExecutingAssembly().GetManifestResourceStream("Services.App.Shell.xaml")!;using var reader=new StreamReader(stream);root=(FrameworkElement)XamlReader.Load(reader.ReadToEnd());Content=root;AppWindow.SetIcon(Path.Combine(AppContext.BaseDirectory,"Assets","Services.ico"));ExtendsContentIntoTitleBar=true;SetTitleBar(Find<Grid>("TitleDrag"));AppWindow.Resize(new Windows.Graphics.SizeInt32(1240,880));var dark=Windows.UI.Color.FromArgb(255,29,48,43);AppWindow.TitleBar.BackgroundColor=dark;AppWindow.TitleBar.InactiveBackgroundColor=dark;AppWindow.TitleBar.ButtonBackgroundColor=dark;AppWindow.TitleBar.ButtonInactiveBackgroundColor=dark;AppWindow.TitleBar.ForegroundColor=Colors.White;AppWindow.TitleBar.ButtonForegroundColor=Colors.White;AppWindow.TitleBar.ButtonInactiveForegroundColor=Colors.LightGray;
  updates=new(root,DispatcherQueue,()=>session.PreserveAsync());
  foreach(string destination in new[]{"Monitor","Activity","Publishers","Settings"}){string target=destination;Find<Button>(destination+"Nav").Click+=(_,_)=>Navigate(target);}
  Find<Button>("RefreshButton").Click+=async(_,_)=>await RefreshAsync();
  Find<Button>("SignInButton").Click+=async(_,_)=>await SignInAsync();
  Find<Button>("RestoreButton").Click+=async(_,_)=>{await session.RestoreAsync();if(session.Client is not null){Navigate("Monitor");await RefreshAsync();}};
  Find<Button>("SignOutButton").Click+=async(_,_)=>{try{await session.SignOutAsync();}catch{Notice("Could not remove the saved session. Try signing out again.");}};
  Find<Button>("CheckImagesButton").Click+=async(_,_)=>await CheckImagesAsync();
  Find<TextBox>("ProjectSearch").TextChanged+=(_,_)=>RenderProjects();
  foreach(var (name,value) in new[]{("AllFilter","all"),("UpdatesFilter","updates"),("AttentionFilter","attention")}){Find<ToggleButton>(name).Click+=(_,_)=>{filter=value;Find<ToggleButton>("AllFilter").IsChecked=filter=="all";Find<ToggleButton>("UpdatesFilter").IsChecked=filter=="updates";Find<ToggleButton>("AttentionFilter").IsChecked=filter=="attention";RenderProjects();};}
  Find<Button>("BackToMonitorButton").Click+=(_,_)=>Navigate("Monitor");
  Find<ScrollViewer>("LogScroll").ViewChanged+=LogViewChanged;
  Find<Button>("OverviewTab").Click+=(_,_)=>{StopLogs();Show("OverviewScroll",true);Show("LogPanel",false);};
  Find<Button>("LogsTab").Click+=async(_,_)=>{Show("OverviewScroll",false);Show("LogPanel",true);await ResetLogsAsync();};
  Find<Button>("ResetLogsButton").Click+=async(_,_)=>await ResetLogsAsync();
  Find<Button>("OlderLogsButton").Click+=async(_,_)=>await ReadLogsAsync(true);
  Find<ToggleButton>("FollowLogsButton").Click+=async(_,_)=>{if(Find<ToggleButton>("FollowLogsButton").IsChecked==true)await FollowLogsAsync();else{StopLogs(false);Find<Button>("OlderLogsButton").IsEnabled=logPage?.HasMore==true;}};
  Find<Button>("ReviewUpdateButton").Click+=async(_,_)=>await ReviewUpdateAsync();
  Find<Button>("ManagePublishersButton").Click+=async(_,_)=>{if(session.Client is {} c)await Windows.System.Launcher.LaunchUriAsync(new Uri(c.Origin,"/"));};
  session.Changed+=()=>DispatcherQueue.TryEnqueue(SessionChanged);
  timer=DispatcherQueue.CreateTimer();timer.Interval=TimeSpan.FromSeconds(15);timer.Tick+=async(_,_)=>await RefreshAsync();
  root.Loaded+=async(_,_)=>{await session.RestoreAsync();if(closed)return;SessionChanged();if(session.Client is not null){Navigate("Monitor");await RefreshAsync();}timer.Start();};
  Closed+=(_,_)=>{closed=true;timer.Stop();StopLogs();updates.Dispose();session.Dispose();};
 }
 void SessionChanged(){if(closed)return;if(!ReferenceEquals(displayedClient,session.Client)){displayedClient=session.Client;projects=[];operations=[];monitor=null;publishers=null;publisherError=null;Find<InfoBar>("PublisherAttention").IsOpen=false;selected=null;healthySnapshot=false;uncertain=false;StopLogs();Find<StackPanel>("ProjectsHost").Children.Clear();Find<StackPanel>("PublisherHost").Children.Clear();Find<StackPanel>("ActivityPanel").Children.Clear();Find<StackPanel>("RecentActivityHost").Children.Clear();Show("DetailPanel",false);Show("MainScroll",true);}
  var c=session.Client;Find<TextBlock>("ServerStatus").Text=session.Restoring?"Restoring connection…":c is null?"Not connected":c.Origin.Host;Find<TextBlock>("UserLabel").Text=session.User is {} user?$"{user.Username}\nAdministrator":"";Find<TextBlock>("ConnectionStatus").Text=session.Restoring?"Restoring connection…":c is null?session.RestoreError??"Sign in to your Services server.":$"{c.Origin.GetLeftPart(UriPartial.Authority)} · {session.User?.Username}";Show("LoginForm",!session.Restoring&&c is null);Show("SignOutButton",!session.Restoring);if(c is null&&!session.Restoring)page="Settings";RenderNavigation();RenderActions();}
 void Navigate(string destination){if(closed)return;selected=null;Show("DetailPanel",false);Show("MainScroll",true);StopLogs();Show("LogPanel",false);Show("OverviewScroll",true);page=session.Client is null&&!session.Restoring?"Settings":destination;RenderNavigation();if(session.Client is not null)_=RefreshAsync();}
 void RenderNavigation(){foreach(string p in new[]{"Monitor","Activity","Publishers","Settings"}){Show(p+"Panel",page==p&&!session.Restoring);Find<Button>(p+"Nav").Background=new SolidColorBrush(p==page?Windows.UI.Color.FromArgb(255,57,83,71):Colors.Transparent);}Find<TextBlock>("PageHeading").Text=session.Restoring?"Services":page;Find<TextBlock>("PageDescription").Text=session.Restoring?"Restoring your saved connection…":page switch{"Monitor"=>"Container health and image updates","Activity"=>"Server operations and monitoring events","Publishers"=>"Publication integrations and reconciliation","Settings"=>"",_=>""};}
 void RenderActions(){bool connected=session.Client is not null;Find<Button>("RefreshButton").IsEnabled=connected&&!busy;Find<Button>("CheckImagesButton").IsEnabled=connected&&healthySnapshot&&!busy&&!uncertain;Find<Button>("ReviewUpdateButton").IsEnabled=connected&&healthySnapshot&&!busy&&!uncertain&&selected?.CanUpdate==true;Find<Button>("SignInButton").IsEnabled=!busy;}
 void Notice(string text,InfoBarSeverity severity=InfoBarSeverity.Warning){Find<InfoBar>("Notice").Message=text;Find<InfoBar>("Notice").Severity=severity;Find<InfoBar>("Notice").IsOpen=true;}
 static string SafeError(Exception e)=>e switch{SessionExpiredException=>"Session expired. Sign in again.",MutationUncertainException=>"Submission outcome is unconfirmed. Refresh monitoring and Activity before retrying; the server may still be working.",LogResetRequiredException=>"Log history rotated or scope changed. Select Reset logs to continue.",ArgumentException a=>a.Message,ApiException a=>$"Server request failed ({a.Status}).",_=>"Server could not be reached. Refresh to retry; existing observations may be stale."};
 async Task SignInAsync(){if(busy)return;busy=true;RenderActions();try{string password=Find<PasswordBox>("PasswordInput").Password;Find<PasswordBox>("PasswordInput").Password="";await session.SignInAsync(Find<TextBox>("ServerInput").Text,Find<TextBox>("UsernameInput").Text,password);SessionChanged();Navigate("Monitor");}catch(Exception e){Notice(SafeError(e));}finally{busy=false;RenderActions();}await RefreshAsync();}
 async Task RefreshAsync(){var c=session.Client;long generation=session.Generation;if(c is null||closed||!await requests.WaitAsync(0))return;busy=true;RenderActions();try{var p=c.ProjectsAsync(session.Token);var m=c.MonitorAsync(session.Token);var o=c.OperationsAsync(session.Token);await Task.WhenAll(p,m,o);if(generation!=session.Generation||closed)return;operations=await o;projects=ProjectPolicy.WithOperations(await p,operations);monitor=await m;healthySnapshot=monitor.Connected&&string.IsNullOrEmpty(monitor.Error)&&monitor.Health(DateTimeOffset.UtcNow)=="Monitoring connected";uncertain=false;Find<TextBlock>("ServerStatus").Text=monitor.Health(DateTimeOffset.UtcNow);RenderProjects();RenderActivity();if(selected is not null){selected=projects.FirstOrDefault(p=>p.Name==selected.Name);if(selected is null){StopLogs();Show("DetailPanel",false);Show("MainScroll",true);}else if(Find<Grid>("LogPanel").Visibility!=Visibility.Visible)RenderDetail();}await RefreshPublishersAsync(c,generation);}
  catch(OperationCanceledException){}catch(Exception e){if(generation==session.Generation&&!closed){healthySnapshot=false;Find<TextBlock>("ServerStatus").Text="Disconnected · observations stale";Find<TextBlock>("HealthHeading").Text="Disconnected or monitoring unavailable";Find<TextBlock>("HealthDetail").Text="Refresh to retry. Project actions are disabled until monitoring recovers.";Notice(SafeError(e));}}finally{busy=false;requests.Release();if(!closed)RenderActions();}}
 void RenderProjects(){projects=PublisherPolicy.WithStatus(projects,publishers);RenderPublisherAttention();var host=Find<StackPanel>("ProjectsHost");host.Children.Clear();string query=Find<TextBox>("ProjectSearch").Text.Trim();var visible=projects.Where(p=>(filter!="updates"||p.UpdateAvailable)&&(filter!="attention"||p.NeedsAttention)&&(p.Name.Contains(query,StringComparison.OrdinalIgnoreCase)||p.Containers.Any(c=>c.Name.Contains(query,StringComparison.OrdinalIgnoreCase)||c.Image?.Contains(query,StringComparison.OrdinalIgnoreCase)==true))).ToArray();Find<TextBlock>("HealthHeading").Text=monitor is null?"No observation yet":!healthySnapshot?monitor.Health(DateTimeOffset.UtcNow):monitor.Incidents.Length>0?$"{monitor.Incidents.Length} incidents need attention":ProjectPolicy.Summary(projects.Select(p=>p with{PublisherAttention=[]}).ToArray());Find<TextBlock>("HealthDetail").Text=$"{projects.Sum(p=>p.Containers.Length)} containers across {projects.Length} projects\nLast observed: {monitor?.LastChecked?.ToLocalTime().ToString("g")??"not observed"}";foreach(var project in visible){var item=new StackPanel{Spacing=5};item.Children.Add(Text(project.Name,19,true));item.Children.Add(Text($"{project.Containers.Length} containers · {project.Status}"+(project.UpdateAvailable?" · Update available":"")+(project.UpdateState is {} state?$" · {state}":""),13));foreach(var attention in project.PublisherAttention)item.Children.Add(Text("Publisher · "+attention,13));var button=new Button{Content=item,HorizontalAlignment=HorizontalAlignment.Stretch,HorizontalContentAlignment=HorizontalAlignment.Stretch,Background=new SolidColorBrush(Colors.White),Padding=new Thickness(20,15,20,15),Tag=project.Name};button.Click+=(_,_)=>{selected=project;selectedContainer=null;StopLogs();Show("LogPanel",false);Show("OverviewScroll",true);RenderDetail();};host.Children.Add(button);}if(visible.Length==0)host.Children.Add(Text("No projects match this view.",14));}
 static TextBlock Text(string text,double size=14,bool bold=false)=>new(){Text=text,FontSize=size,FontWeight=bold?Microsoft.UI.Text.FontWeights.SemiBold:Microsoft.UI.Text.FontWeights.Normal,TextWrapping=TextWrapping.Wrap,IsTextSelectionEnabled=true};
 static Border Card(UIElement content)=>new(){Child=content,Background=new SolidColorBrush(Colors.White),BorderBrush=new SolidColorBrush(Windows.UI.Color.FromArgb(255,220,227,218)),BorderThickness=new Thickness(1),CornerRadius=new CornerRadius(10),Padding=new Thickness(18)};
 void RenderDetail(){if(selected is null)return;Show("MainScroll",false);Show("DetailPanel",true);Find<TextBlock>("DetailHeading").Text=selected.Name+(selectedContainer is null?"":" / "+selected.Containers.FirstOrDefault(c=>c.Id==selectedContainer)?.Name);var host=Find<StackPanel>("OverviewHost");host.Children.Clear();if(selectedContainer is not null){var all=new Button{Content="All containers"};all.Click+=(_,_)=>{selectedContainer=null;StopLogs();RenderDetail();};host.Children.Add(all);}foreach(var c in selected.Containers.Where(c=>selectedContainer is null||c.Id==selectedContainer)){var panel=new StackPanel{Spacing=8};panel.Children.Add(Text(c.Name,17,true));panel.Children.Add(Text($"{c.State} · Health: {c.Health??"not reported"} · Monitor: {c.MonitorStatus??"not reported"}\n{c.MonitorReason}\nImage: {c.Image}\nRestarts: {c.RestartCount} · Started: {c.StartedAt??"unknown"}\nExit code: {c.ExitCode} · OOM killed: {c.OomKilled}\nCurrent digest: {c.CurrentDigest??"unknown"}\nProposed digest: {c.ProposedDigest??"not checked"}\nImage check: {c.UpdateStatus??"not checked"} · {c.UpdateCheckedAt}\n{c.UpdateError}\n{c.HealthOutput}"));if(c.UpdatePublication is {} publication)panel.Children.Add(Text("Publication\n"+Pretty(publication),12));var inspect=new Button{Content="Inspect container / logs",Tag=c.Id};inspect.Click+=(_,_)=>{selectedContainer=c.Id;StopLogs();RenderDetail();};panel.Children.Add(inspect);host.Children.Add(Card(panel));}RenderActions();}
 void RenderActivity(){foreach(string name in new[]{"ActivityPanel","RecentActivityHost"}){var host=Find<StackPanel>(name);host.Children.Clear();foreach(var op in operations.Take(name=="RecentActivityHost"?3:int.MaxValue)){var panel=new StackPanel{Spacing=6};panel.Children.Add(Text($"{op.Project} · {op.Action} · {op.State}"+(op.NeedsAttention?" · Attention":""),16,true));panel.Children.Add(Text($"Operation {op.Id} · {op.QueuedAt}\n{op.Phase}\n"+string.Join("\n",op.Messages)+(op.Error is null?"":"\n"+op.Error),13));host.Children.Add(Card(panel));}foreach(var ev in (monitor?.Events??[]).Take(name=="RecentActivityHost"?3:int.MaxValue))host.Children.Add(Card(Text($"{ev.Project} · {ev.Name} · {ev.Kind}\n{ev.Message}\n{ev.Time}")));if(host.Children.Count==0)host.Children.Add(Text("No server activity recorded."));}}
 async Task RefreshPublishersAsync(ServicesClient client,long generation){try{var status=await client.PublishersAsync(session.Token);if(generation!=session.Generation||closed)return;publishers=status;publisherError=null;RenderProjects();Find<TextBlock>("PublisherStatus").Text=status.Available?"Publisher integrations · Runtime health is shown separately in Monitor.":status.Reason??"Publishers are not configured on this server.";var host=Find<StackPanel>("PublisherHost");host.Children.Clear();foreach(var c in status.Connections){var panel=new StackPanel{Spacing=8};panel.Children.Add(Text(c.Name,19,true));panel.Children.Add(Text($"{c.IntegrationHealth}\nImage: {c.ImageRepository}\nState: {c.State}\n{c.Error}"));if(c.Reconciliation is {} r)panel.Children.Add(Text("Reconciliation\n"+Pretty(r),13));if(c.LastPublication is {} p)panel.Children.Add(Text("Last publication\n"+Pretty(p),13));if(c.Deletion is {} d)panel.Children.Add(Text("Removal requires attention\n"+Pretty(d),13));host.Children.Add(Card(panel));}if(status.Connections.Length==0)host.Children.Add(Text("No publisher connections."));}catch(Exception e){if(generation==session.Generation&&!closed){publishers=null;publisherError="Publisher status unavailable; integration health is unknown.";RenderProjects();Find<StackPanel>("PublisherHost").Children.Clear();Find<TextBlock>("PublisherStatus").Text=publisherError;Notice(SafeError(e));}}}
 void RenderPublisherAttention(){var bar=Find<InfoBar>("PublisherAttention");var attention=(publishers?.Connections??[]).Where(c=>c.IntegrationHealth.StartsWith("Attention",StringComparison.Ordinal)).Select(c=>$"{c.Name}: {c.IntegrationHealth}").ToArray();bar.Message=publisherError??(publishers is {Available:false}?publishers.Reason??"Publisher integrations are unavailable.":string.Join("\n",attention)+"\nPublisher delivery is separate from container runtime health.");bar.IsOpen=publisherError is not null||publishers is {Available:false}||attention.Length>0;}
 async void LogViewChanged(object? sender,ScrollViewerViewChangedEventArgs args){var scroll=Find<ScrollViewer>("LogScroll");if(programmaticLogScroll){lastLogOffset=scroll.VerticalOffset;if(!args.IsIntermediate)programmaticLogScroll=false;return;}if(closed||selected is null||Find<Grid>("LogPanel").Visibility!=Visibility.Visible)return;bool browsing=scroll.VerticalOffset<lastLogOffset&&scroll.ScrollableHeight-scroll.VerticalOffset>24;lastLogOffset=scroll.VerticalOffset;if(browsing&&Find<ToggleButton>("FollowLogsButton").IsChecked==true){StopLogs(false);Find<Button>("OlderLogsButton").IsEnabled=logPage?.HasMore==true;}if(!args.IsIntermediate&&scroll.VerticalOffset<=80&&logPage?.HasMore==true&&!logBusy&&Find<ToggleButton>("FollowLogsButton").IsChecked!=true)await ReadLogsAsync(true);}
 static string Pretty(JsonElement element)=>JsonSerializer.Serialize(element,new JsonSerializerOptions{WriteIndented=true});
 async Task CheckImagesAsync(){var c=session.Client;long generation=session.Generation;if(c is null||!healthySnapshot||uncertain||!await requests.WaitAsync(0))return;busy=true;RenderActions();try{await c.CheckImagesAsync(session.Token);if(generation==session.Generation)Notice("Image check completed. Refreshing observations.",InfoBarSeverity.Informational);}catch(Exception e){if(generation==session.Generation){uncertain=e is MutationUncertainException;Notice(SafeError(e));}}finally{busy=false;requests.Release();RenderActions();}await RefreshAsync();}
 async Task ReviewUpdateAsync()
 {
  var c=session.Client;var target=selected;long generation=session.Generation;var token=session.Token;
  bool IsCurrent()=>!closed&&generation==session.Generation&&ReferenceEquals(c,session.Client);
  bool CanContinue()=>IsCurrent()&&ReferenceEquals(target,selected)&&healthySnapshot&&!uncertain;
  if(c is null||target is null||!target.CanUpdate||!CanContinue()||busy||!await requests.WaitAsync(0))return;
  bool submitting=false;
  const string checking="Checking running images and registry tags for this project…";
  busy=true;RenderActions();
  try
  {
   Notice(checking,InfoBarSeverity.Informational);
   var review=await c.ReviewProjectUpdateAsync(target,token);
   if(!CanContinue())return;
   string? rollback=review.RollbackServices.Count==0?null:
    $"Registry rollback detected for {string.Join(", ",review.RollbackServices)}. The older images are not offered as updates.";
   if(review.State!=ProjectReviewState.Available)
   {
    if(review.State==ProjectReviewState.AlreadyCurrent)Notice("Already current. The running images match the checked tags; no update was submitted.",InfoBarSeverity.Informational);
    else if(review.State==ProjectReviewState.Blocked)Notice("A project operation is active. Check Activity before reviewing again.");
    else Notice(rollback??"Unable to verify a project update. No update was submitted.");
    return;
   }
   Find<InfoBar>("Notice").IsOpen=false;
   var detail=new StackPanel{Spacing=12};
   detail.Children.Add(Text("The checked tags point to different images. Different does not mean newer. Services may be recreated and briefly interrupted. This action does not offer rollback."));
   if(rollback is not null)detail.Children.Add(Text(rollback));
   foreach(var image in review.Targets)detail.Children.Add(Text($"{image.Service}\n{image.Reference}\nReviewed digest: {image.Digest}",13));
   var dialog=new ContentDialog{XamlRoot=root.XamlRoot,Title=$"Update {target.Name}?",Content=new ScrollViewer{Content=detail,MaxHeight=420},PrimaryButtonText="Update project",CloseButtonText="Cancel",DefaultButton=ContentDialogButton.Close};
   if(await dialog.ShowAsync()!=ContentDialogResult.Primary||!CanContinue())return;
   var inventory=c.ProjectsAsync(token);var active=c.OperationsAsync(token);var health=c.MonitorAsync(token);
   await Task.WhenAll(inventory,active,health);
   if(!CanContinue())return;
   var current=ProjectPolicy.WithOperations(await inventory,await active).SingleOrDefault(p=>p.Name==target.Name);
   if(current is null||current.UpdateState is not null||
      !review.Targets.All(image=>current.Containers.Any(member=>member.Project==target.Name&&member.State=="running"&&
       member.Service==image.Service&&member.Image==image.Reference))||
      (await health).Health(DateTimeOffset.UtcNow)!="Monitoring connected")
   {
    Notice("Project or monitoring changed after review. Refresh and review again; no update was submitted.");return;
   }
   submitting=true;
   var op=await c.UpdateProjectAsync(review,token);
   if(IsCurrent()){uncertain=true;Notice($"Accepted operation {op.Id} · {op.State}. Track it in Activity.",InfoBarSeverity.Informational);}
  }
  catch(Exception e)
  {
   if(IsCurrent())
   {
    uncertain=e is MutationUncertainException;
    Notice(e switch{
     SessionExpiredException or MutationUncertainException=>SafeError(e),
     _ when !submitting=>"Unable to verify a project update. No update was submitted.",
     ApiException {Status:409}=>"The reviewed update is no longer eligible. Refresh and review again; check Activity for any active operation.",
     _=>SafeError(e)
    });
   }
  }
  finally
  {
   busy=false;requests.Release();
   if(!closed)
   {
    var notice=Find<InfoBar>("Notice");
    if(notice.Message==checking)notice.IsOpen=false;
    RenderActions();
   }
  }
  if(submitting&&IsCurrent())await RefreshAsync();
 }
 void StopLogs(bool clear=true){logLifetime.Cancel();logLifetime=new();logBusy=false;logScrollRevision++;programmaticLogScroll=false;Find<ToggleButton>("FollowLogsButton").IsChecked=false;if(clear){logs.Clear();logPage=null;Find<TextBlock>("LogText").Text="";Find<TextBlock>("LogWarnings").Text="";}}
 async Task ResetLogsAsync(){StopLogs();await ReadLogsAsync(false);}
 async Task ReadLogsAsync(bool older){var c=session.Client;var project=selected;long generation=session.Generation;var scopeToken=logLifetime.Token;if(c is null||project is null||logBusy||older&&logPage?.HasMore!=true)return;logBusy=true;Find<Button>("OlderLogsButton").IsEnabled=false;try{var page=await c.LogsAsync(new(project.Name,selectedContainer,older?logPage?.NextCursor:null),scopeToken);if(scopeToken.IsCancellationRequested||generation!=session.Generation||closed)return;if(older){logPage=page with{NextAfter=logPage?.NextAfter};}else logPage=page;logs.Merge(page.Entries,older);RenderLogs(page,older);}catch(OperationCanceledException){}catch(Exception e){if(!scopeToken.IsCancellationRequested&&generation==session.Generation){Find<TextBlock>("LogWarnings").Text=SafeError(e);if(e is LogResetRequiredException){logPage=null;Find<ToggleButton>("FollowLogsButton").IsChecked=false;}}}finally{if(!scopeToken.IsCancellationRequested){logBusy=false;Find<Button>("OlderLogsButton").IsEnabled=logPage?.HasMore==true&&!Find<ToggleButton>("FollowLogsButton").IsChecked.GetValueOrDefault();}}}
 void RenderLogs(LogPage page,bool older=false){var scroll=Find<ScrollViewer>("LogScroll");double remainingHeight=scroll.ExtentHeight-scroll.VerticalOffset;programmaticLogScroll=true;int revision=++logScrollRevision;var token=logLifetime.Token;Find<TextBlock>("LogText").Text=string.Join("\n",logs.Entries.Select(e=>$"{e.Timestamp} {e.Container} {e.Stream} {e.Message}"));Find<TextBlock>("LogWarnings").Text=string.Join("\n",page.Warnings.Select(w=>$"{w.Container}: {w.Message}"))+(logs.Trimmed?"\nViewer history trimmed to its safety limit.":"");scroll.UpdateLayout();programmaticLogScroll=true;double target=older?Math.Clamp(scroll.ExtentHeight-remainingHeight,0,scroll.ScrollableHeight):scroll.ScrollableHeight;scroll.ChangeView(null,target,null,true);lastLogOffset=scroll.VerticalOffset;DispatcherQueue.TryEnqueue(()=>{if(!token.IsCancellationRequested&&revision==logScrollRevision&&Math.Abs(scroll.VerticalOffset-target)<1){lastLogOffset=scroll.VerticalOffset;programmaticLogScroll=false;}});}
 async Task FollowLogsAsync(){var c=session.Client;var p=selected;var token=logLifetime.Token;long generation=session.Generation;if(c is null||p is null||logBusy||logPage?.NextAfter is null){Find<ToggleButton>("FollowLogsButton").IsChecked=false;return;}Find<Button>("OlderLogsButton").IsEnabled=false;logBusy=true;try{while(!token.IsCancellationRequested&&generation==session.Generation&&Find<ToggleButton>("FollowLogsButton").IsChecked==true){var next=await c.LogsAsync(new(p.Name,selectedContainer,After:logPage.NextAfter),token);if(token.IsCancellationRequested||generation!=session.Generation||closed)return;logPage=next with{HasMore=logPage.HasMore,NextCursor=logPage.NextCursor};logs.Merge(next.Entries,false);RenderLogs(next);if(next.NextAfter is null)throw new LogResetRequiredException();if(!next.HasNewer)await Task.Delay(1500,token);}}catch(OperationCanceledException){}catch(Exception e){if(!token.IsCancellationRequested&&generation==session.Generation){Find<TextBlock>("LogWarnings").Text=SafeError(e);Find<ToggleButton>("FollowLogsButton").IsChecked=false;if(e is LogResetRequiredException)logPage=null;}}finally{if(!token.IsCancellationRequested){logBusy=false;Find<Button>("OlderLogsButton").IsEnabled=logPage?.HasMore==true;}}}
}
