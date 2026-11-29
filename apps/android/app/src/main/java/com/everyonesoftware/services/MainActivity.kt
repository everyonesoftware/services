package com.everyonesoftware.services

import android.content.Intent
import android.net.Uri
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.ui.platform.testTag
import kotlinx.coroutines.flow.distinctUntilChanged
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.viewmodel.compose.viewModel
import kotlinx.coroutines.*

private val Accent = Color(0xff23695b)
private val Background = Color(0xfff8f9f6)
private val Ink = Color(0xff1d302b)
class MainActivity: ComponentActivity() {
 override fun onCreate(savedInstanceState: Bundle?) { super.onCreate(savedInstanceState); setContent { ServicesApp() } }
}
@Composable fun ServicesApp(model: AppModel = viewModel()) {
 val colors = lightColorScheme(primary=Accent,background=Background,surface=Background,onSurface=Ink,secondaryContainer=Color(0xffd6e4cc))
 MaterialTheme(colorScheme=colors) {
  var route by rememberSaveable { mutableStateOf("Monitor") }
  var projectName by rememberSaveable { mutableStateOf<String?>(null) }
  var containerId by rememberSaveable { mutableStateOf<String?>(null) }
  var publisherId by rememberSaveable { mutableStateOf<String?>(null) }
  val client = model.api
  LaunchedEffect(client) { projectName=null; containerId=null; publisherId=null; if (client != null) route="Monitor" }
  LaunchedEffect(client) { if (client != null) while (true) { delay(15_000); model.refresh() } }
  BackHandler(projectName != null || publisherId != null) { model.dismissReview(); if (containerId != null) containerId=null else { projectName=null; publisherId=null } }
  Scaffold(containerColor=Background, bottomBar = {
   NavigationBar(containerColor=Color(0xffedf2e9)) {
    listOf("Monitor" to Icons.Outlined.Dashboard,"Activity" to Icons.Outlined.History,"Publishers" to Icons.Outlined.CloudUpload,"Settings" to Icons.Outlined.Settings).forEach { (name,icon) ->
     NavigationBarItem(selected=route==name,onClick={model.dismissReview();route=name;projectName=null;containerId=null;publisherId=null},icon={Icon(icon,contentDescription=null)},label={Text(name,maxLines=1,fontSize=12.sp)})
    }
   }
  }) { padding ->
   Column(Modifier.padding(padding).fillMaxSize()) {
    Row(Modifier.fillMaxWidth().padding(horizontal=20.dp,vertical=14.dp),horizontalArrangement=Arrangement.SpaceBetween) {
     Text("services",fontSize=25.sp,fontWeight=FontWeight.Bold,color=Ink)
     Text(when { model.restoring -> "Restoring…"; client==null -> "Disconnected"; model.connection == "stale" -> "Stale"; model.connection == "disconnected" -> "Engine disconnected"; model.snapshot==null -> "Loading…"; else -> "● Connected" },color=Accent,modifier=Modifier.padding(top=7.dp),fontSize=13.sp)
    }
    if (model.busy) LinearProgressIndicator(Modifier.fillMaxWidth())
    model.error?.let { Notice(it,true) }
    model.message?.let { message ->
     Row(Modifier.fillMaxWidth().background(Color(0xffe9efe5)), verticalAlignment=androidx.compose.ui.Alignment.CenterVertically) {
      Text(message, Modifier.weight(1f).padding(14.dp), style=MaterialTheme.typography.bodyMedium)
      IconButton(onClick=model::dismissMessage) { Icon(Icons.Outlined.Close,contentDescription="Dismiss notification") }
     }
    }
    when (route) {
     "Settings" -> SettingsScreen(model)
     else -> if (client == null) {
      Column(Modifier.padding(20.dp),verticalArrangement=Arrangement.spacedBy(16.dp)) { Text(route,style=MaterialTheme.typography.headlineLarge); Text("Connect to your server"); Text("Sign in to an existing Services server to view live inventory and activity."); Button(onClick={route="Settings"}) { Text("Open connection settings") } }
     } else when (route) {
      "Monitor" -> {
       val project = model.snapshot?.projects?.singleOrNull { it.name==projectName }
       if (projectName != null && project != null) ProjectScreen(model,project,containerId,{containerId=it},{if(containerId!=null) containerId=null else projectName=null})
       else MonitorScreen(model,onPublisher={ publisherId=it; route="Publishers" },onProject={ projectName=it; containerId=null })
      }
      "Activity" -> ActivityScreen(model)
      "Publishers" -> PublishersScreen(model,publisherId,{publisherId=it})
     }
    }
   }
  }
  model.review?.let { review ->
   val result = review.result
   val ready = result?.state == ProjectReviewState.Ready
   AlertDialog(onDismissRequest=model::dismissReview,title={Text("Review project update")},text={
    Column(Modifier.verticalScroll(rememberScrollState()),verticalArrangement=Arrangement.spacedBy(12.dp)) {
     Text(review.offer.projectName,style=MaterialTheme.typography.titleLarge)
     when (result?.state) {
      null -> Text("Checking registry images…")
      ProjectReviewState.Unverifiable -> {
       Text("Cannot verify an update.",fontWeight=FontWeight.Bold)
       Text(result.failure ?: "The registry check did not return complete, matching image information.")
      }
      ProjectReviewState.AlreadyCurrent -> Text("The project is already current. There is no registry image change to apply.")
      ProjectReviewState.Stale -> {
       Text("This update offer is stale. Refresh and review again.")
       result.failure?.let { Text(it) }
      }
      ProjectReviewState.Rollback -> Text("No verified image change is offered for this project.")
      ProjectReviewState.Blocked -> Text("A project operation is active. Check Activity and review again when it finishes.")
      ProjectReviewState.Ready -> {
       Text("Different registry images are available. Updating recreates affected containers and may cause downtime. Running network-sharing dependents may also be recreated; intentionally stopped services stay stopped.")
       Text("The server checks the exact reviewed digests before applying the change. Follow progress in Activity.")
       result.targets.forEach { target ->
        Text(target.service,fontWeight=FontWeight.Bold)
        Text(target.reference,fontFamily=FontFamily.Monospace)
        result.project!!.containers.filter { it.service == target.service && it.updateAvailable }.map { it.currentDigest }.distinct().forEach { digest ->
         Text("Current: $digest",fontFamily=FontFamily.Monospace)
        }
        Text("Proposed: ${target.digest}",fontFamily=FontFamily.Monospace)
       }
      }
     }
     if (!result?.rollbackServices.isNullOrEmpty()) Text("Registry rollback detected for ${result!!.rollbackServices.joinToString()}. The older image is not offered as an update.")
    }
   },confirmButton={
    if (ready) Button(onClick=model::applyUpdate,enabled=!model.busy && model.connection == "connected") { Text("Approve project update") }
    else if (result?.state == ProjectReviewState.Unverifiable) TextButton(onClick=model::retryReview,enabled=!model.busy && model.connection == "connected") { Text("Retry check") }
   },dismissButton={TextButton(onClick=model::dismissReview){Text(if (ready || result == null) "Cancel" else "Close")}})
  }
 }
}
@Composable private fun Notice(message: String, error: Boolean = false) {
 Text(message,Modifier.fillMaxWidth().background(if(error) Color(0xffffe9df) else Color(0xffe9efe5)).padding(14.dp),color=if(error) Color(0xff80381e) else Ink,style=MaterialTheme.typography.bodyMedium)
}
@Composable private fun Section(title: String, body: @Composable ColumnScope.() -> Unit) {
 OutlinedCard(Modifier.fillMaxWidth(),colors=CardDefaults.outlinedCardColors(containerColor=Color.White)) { Column(Modifier.padding(18.dp),verticalArrangement=Arrangement.spacedBy(10.dp)) { Text(title,style=MaterialTheme.typography.titleMedium,fontWeight=FontWeight.SemiBold); body() } }
}
@Composable private fun MonitorScreen(model: AppModel,onPublisher:(String)->Unit,onProject:(String)->Unit) {
 var query by rememberSaveable { mutableStateOf("") }; var filter by rememberSaveable { mutableStateOf("All") }
 val snapshot = model.snapshot
 val projects = snapshot?.projects.orEmpty().filter { p -> (p.name.contains(query,true)||p.containers.any { it.name.contains(query,true) }) && when(filter){"Updates"->p.updateAvailable;"Attention"->projectNeedsAttention(p) || snapshot?.monitor?.incidents?.any { it.project==p.name }==true;else->true} }
 LazyColumn(Modifier.fillMaxSize().padding(horizontal=20.dp).testTag("monitor-project-list"),verticalArrangement=Arrangement.spacedBy(14.dp),contentPadding=PaddingValues(bottom=24.dp)) {
  item { Text("Monitor",style=MaterialTheme.typography.headlineLarge); Text("Container health and image updates",Modifier.padding(top=6.dp),color=Color(0xff647468)) }
  item { Row(horizontalArrangement=Arrangement.spacedBy(10.dp)) { OutlinedButton(onClick=model::refresh,enabled=!model.busy) { Text("Refresh") }; Button(onClick=model::checkImages,enabled=!model.busy && model.connection == "connected") { Text("Check images") } } }
  items(monitorPublisherAttention(snapshot,filter,query),key={"publisher-attention-${it.id}"}) { publisher ->
   OutlinedCard(onClick={onPublisher(publisher.id)},modifier=Modifier.fillMaxWidth()) {
    Column(Modifier.padding(16.dp),verticalArrangement=Arrangement.spacedBy(6.dp)) {
     Text("Publisher attention",fontWeight=FontWeight.SemiBold)
     Text(publisher.repository.fullName)
     Text(publisher.reconciliation?.message?.ifBlank { null } ?: publisher.reconciliation?.state ?: publisher.state)
     Text("Inspect publisher →",color=Accent)
    }
   }
  }
  if(snapshot?.publishers?.available==false && filter!="Updates") item { Notice("Publisher integration unavailable: ${snapshot.publishers.reason}",true) }
  item { Section(when { snapshot==null -> "Loading monitoring"; model.connection == "stale" -> "Monitoring data is stale"; !snapshot.monitor.connected -> "Docker engine disconnected"; snapshot.monitor.incidents.isNotEmpty() -> "Attention required"; else -> "Monitoring connected" }) {
   Text(if(snapshot==null) "Waiting for the server" else "${snapshot.projects.sumOf { it.containers.size }} containers across ${snapshot.projects.size} projects")
   snapshot?.monitor?.lastChecked?.let { Text("Last observed $it",style=MaterialTheme.typography.bodySmall) }; snapshot?.monitor?.error?.let { Text(it) }
  } }
  item { Text("Projects",style=MaterialTheme.typography.titleLarge); OutlinedTextField(value=query,onValueChange={query=it},label={Text("Search projects or containers")},modifier=Modifier.fillMaxWidth(),singleLine=true)
   Row(horizontalArrangement=Arrangement.spacedBy(8.dp)) { listOf("All","Updates","Attention").forEach { option -> FilterChip(selected=option==filter,onClick={filter=option},label={Text(option)}) } }
  }
  items(projects,key={it.name}) { p ->
   OutlinedCard(onClick={onProject(p.name)},modifier=Modifier.fillMaxWidth(),colors=CardDefaults.outlinedCardColors(containerColor=Color.White)) {
    Column(Modifier.padding(17.dp),verticalArrangement=Arrangement.spacedBy(8.dp)) {
     Text(p.name,fontSize=20.sp,fontWeight=FontWeight.SemiBold); Text("${p.containers.size} containers · ${p.status}")
     if (p.updateAvailable) Text("Image updates available →",color=Accent)
     if (p.updateState.isNotBlank()) Text("Update ${p.updateState}")
    }
   }
  }
  if(snapshot!=null && projects.isEmpty()) item { Text("No projects match this view.",Modifier.padding(vertical=16.dp)) }
  snapshot?.monitor?.incidents?.forEach { incident -> item { Section("${incident.project} / ${incident.name}") { Text("${incident.status}: ${incident.reason}") } } }
  item { Text("Recent activity",style=MaterialTheme.typography.titleLarge) }
  items(snapshot?.monitor?.events.orEmpty().take(5),key={it.id}) { event -> EventRow(event) }
 }
}
@Composable private fun EventRow(event: Event) { Column(Modifier.fillMaxWidth().padding(vertical=8.dp),verticalArrangement=Arrangement.spacedBy(5.dp)) { Text(event.message,fontWeight=FontWeight.Medium); Text("${event.project} · ${event.kind} · ${event.time}",style=MaterialTheme.typography.bodySmall); HorizontalDivider(Modifier.padding(top=8.dp)) } }
@Composable private fun ProjectScreen(model: AppModel, project: Project, containerId: String?, onContainer:(String)->Unit, onBack:()->Unit) {
 var tab by rememberSaveable(project.name,containerId) { mutableStateOf("Overview") }
 val container = project.containers.singleOrNull { it.id==containerId }
 Column(Modifier.fillMaxSize().padding(horizontal=20.dp)) {
  TextButton(onClick=onBack) { Text(if(containerId==null) "← Monitor" else "← ${project.name}") }
  Text(container?.name ?: project.name,style=MaterialTheme.typography.headlineMedium)
  Text(if(container==null) "Compose project · ${project.containers.size} containers" else "${container.state} · ${container.health.ifBlank { "No health check" }}",Modifier.padding(vertical=8.dp))
  Row { listOf("Overview","Logs").forEach { name -> TextButton(onClick={tab=name}) { Text(name,fontWeight=if(tab==name) FontWeight.Bold else FontWeight.Normal) } } }; HorizontalDivider()
  if(tab=="Logs") LogScreen(model,project.name,container?.id)
  else LazyColumn(Modifier.fillMaxSize().testTag("project-overview-list"),verticalArrangement=Arrangement.spacedBy(14.dp),contentPadding=PaddingValues(vertical=16.dp)) {
   if(container!=null) item { Section("Container details") {
    SelectionContainer { Column(verticalArrangement=Arrangement.spacedBy(10.dp)) { Text("ID: ${container.id}"); Text("Image: ${container.image}"); Text("State: ${container.state}"); Text("Monitor: ${container.monitorStatus}"); Text(container.monitorReason); Text("Restart count: ${container.restartCount}"); if(container.healthOutput.isNotBlank()) Text(container.healthOutput); Text("Current digest: ${container.currentDigest}"); Text("Proposed digest: ${container.proposedDigest}"); if(container.updateError.isNotBlank()) Text(container.updateError) } }
   } }
   else items(project.containers,key={it.id}) { c -> OutlinedCard(onClick={onContainer(c.id)},modifier=Modifier.fillMaxWidth()) { Column(Modifier.padding(18.dp),verticalArrangement=Arrangement.spacedBy(6.dp)) { Text(c.name,style=MaterialTheme.typography.titleMedium); Text("${c.state} · ${c.health.ifBlank { c.monitorStatus }}"); Text(c.image,style=MaterialTheme.typography.bodySmall); if(c.updateAvailable) Text("Image update available",color=Accent) } } }
   if(project.updateAvailable) item { Section("Image update available") { Text("Review changes for this Compose project before updating."); Button(onClick={model.reviewUpdate(project)},enabled=!model.busy && model.connection == "connected" && canReviewProject(project,model.snapshot?.operations.orEmpty())) { Text("Review project update") } } }
  }
 }
}
@Composable private fun LogScreen(model: AppModel,project: String,container: String?) {
 val api = model.api ?: return
 var window by remember(api,project,container) { mutableStateOf(LogWindow()) }
 var follow by rememberSaveable(project,container) { mutableStateOf(false) }
 var error by remember(api,project,container) { mutableStateOf<String?>(null) }; var resetRequired by remember(api,project,container) { mutableStateOf(false) }
 var loading by remember { mutableStateOf(false) }; var query by rememberSaveable(project,container) { mutableStateOf("") }
 var stream by rememberSaveable(project,container) { mutableStateOf("All") }; var reset by remember { mutableIntStateOf(0) }
 val scope = rememberCoroutineScope()
 val listState = rememberLazyListState()
 val visibleEntries = window.entries.filter { (stream=="All"||it.stream==stream) && "${it.timestamp} ${it.container} ${it.message}".contains(query,true) }
 suspend fun load(older: Boolean=false,newer: Boolean=false): Boolean {
  if(loading || resetRequired) return false
  if(older) follow=false
  loading=true
  val anchor = listState.layoutInfo.visibleItemsInfo.firstOrNull()?.key as? String
  val offset = listState.firstVisibleItemScrollOffset
  try {
   val page = api.logs(project,container,if(older) window.cursor else null,if(newer) window.after else null)
   window=window.accept(page,older,newer); error=null
   val filtered = window.entries.filter { (stream=="All"||it.stream==stream) && "${it.timestamp} ${it.container} ${it.message}".contains(query,true) }
   if(older && anchor!=null) listState.requestScrollToItem(filtered.indexOfFirst { it.id==anchor }.coerceAtLeast(0),offset)
   else if(newer && follow && filtered.isNotEmpty()) listState.requestScrollToItem(filtered.lastIndex)
   return page.hasNewer
  } catch(e: Exception) {
   if(e is CancellationException) throw e
   if(e is ApiFailure && e.status==401) return false // The session observer handles revocation.
   if((e is ApiFailure && e.status in setOf(400,409) && (older||newer)) || e is IllegalStateException) { resetRequired=true; follow=false }
   error=e.message
   return false
  } finally { loading=false }
 }
 LaunchedEffect(api,project,container,reset) { resetRequired=false; load() }
 LaunchedEffect(api,project,container,follow,reset,query,stream) {
  if(follow) while(isActive && !resetRequired) {
   if(window.after!=null) { do { val moreNewer=load(newer=true) } while(moreNewer && isActive && follow && !resetRequired) }
   delay(1500)
  }
 }
 LaunchedEffect(api,project,container,listState,query,stream) {
  snapshotFlow { Triple(listState.isScrollInProgress,listState.firstVisibleItemIndex,listState.firstVisibleItemScrollOffset) }.distinctUntilChanged().collect { (scrolling,index,_) ->
   if(scrolling && listState.canScrollForward) follow=false
   if(scrolling && index==0 && window.more && !loading && !resetRequired) load(older=true)
  }
 }
 Column(Modifier.fillMaxSize(),verticalArrangement=Arrangement.spacedBy(10.dp)) {
  Row(horizontalArrangement=Arrangement.spacedBy(8.dp)) {
   TextButton(onClick={scope.launch { load(older=true) }},enabled=window.more && !loading && !resetRequired) { Text("Load older") }
   FilterChip(selected=follow,onClick={follow=!follow},enabled=!resetRequired,label={Text(if(follow) "Following live" else "Follow live")})
  }
  OutlinedTextField(value=query,onValueChange={query=it},label={Text("Search log messages")},modifier=Modifier.fillMaxWidth(),singleLine=true)
  Row(horizontalArrangement=Arrangement.spacedBy(8.dp)) { listOf("All","stdout","stderr","tty").forEach { value -> FilterChip(selected=stream==value,onClick={stream=value},label={Text(value)}) } }
  if(loading) LinearProgressIndicator(Modifier.fillMaxWidth())
  window.warnings.forEach { Notice("${it.container}: ${it.message}") }
  if(window.trimmed) Notice("Viewer limit reached; some lines were trimmed.")
  error?.let { Notice(it,true) }
  if(resetRequired || error!=null) TextButton(onClick={follow=false;reset++;window=LogWindow()}) { Text("Reset log history") }
  if(window.entries.isEmpty() && !loading && error==null) Text("No log entries returned by the server.")
  LazyColumn(Modifier.fillMaxSize().background(Ink).padding(12.dp).testTag("log-lines"),state=listState) {
   items(visibleEntries,key={it.id}) { entry ->
    SelectionContainer { Text("${entry.timestamp} ${entry.container} ${entry.stream}\n${entry.message}",fontFamily=FontFamily.Monospace,color=Color(0xffd8e4d8),fontSize=13.sp,modifier=Modifier.padding(bottom=10.dp)) }
   }
  }
 }
}
@Composable private fun ActivityScreen(model: AppModel) {
 LazyColumn(Modifier.fillMaxSize().padding(horizontal=20.dp),verticalArrangement=Arrangement.spacedBy(14.dp),contentPadding=PaddingValues(bottom=24.dp)) {
  item { Text("Activity",style=MaterialTheme.typography.headlineLarge); Text("Server operations and monitor events",Modifier.padding(vertical=8.dp)); OutlinedButton(onClick=model::refresh,enabled=!model.busy){Text("Refresh")} }
  item { Text("Docker operations",style=MaterialTheme.typography.titleLarge) }
  items(model.snapshot?.operations.orEmpty(),key={it.id}) { operation -> Section("${operation.project} · ${operation.action}") { Text("${operation.state} · ${operation.queuedAt}"); Text("Operation ${operation.id}",style=MaterialTheme.typography.bodySmall); if(operation.needsAttention) Notice("Needs attention",true); operation.messages.forEach { Text(it) }; if(operation.error.isNotBlank()) Text(operation.error,color=MaterialTheme.colorScheme.error) } }
  if(model.snapshot?.operations.isNullOrEmpty()) item { Text("No server operations returned.") }
  item { Text("Monitor events",style=MaterialTheme.typography.titleLarge) }
  items(model.snapshot?.monitor?.events.orEmpty(),key={it.id}) { EventRow(it) }
 }
}
@Composable private fun PublishersScreen(model: AppModel,selectedId: String?,onSelect:(String?)->Unit) {
 val publishers = model.snapshot?.publishers
 val selected = publishers?.connections?.singleOrNull { it.id==selectedId }
 val context = LocalContext.current
 LazyColumn(Modifier.fillMaxSize().padding(horizontal=20.dp),verticalArrangement=Arrangement.spacedBy(14.dp),contentPadding=PaddingValues(bottom=24.dp)) {
  item { Text("Publishers",style=MaterialTheme.typography.headlineLarge); Text("Connections that deliver publication receipts.",Modifier.padding(vertical=8.dp)) }
  if(selected!=null) {
   item { TextButton(onClick={onSelect(null)}){Text("← Publishers")} }
   item { Section(selected.repository.fullName) {
    Text(if(selected.attention) "Integration needs attention" else "Publication delivery verified",fontWeight=FontWeight.Bold)
    Text("State: ${selected.state}"); Text("Repository ID: ${selected.repository.id}"); Text("Image: ${selected.imageRepository}")
    Text("Configured: ${selected.configured ?: "unknown"} · Credential available: ${selected.credentialAvailable ?: "unknown"}")
    if(selected.error.isNotBlank()) Notice(selected.error,true)
    if(selected.remoteDisablePending) Notice("Remote disable pending",true)
    selected.reconciliation?.let { Text("Reconciliation: ${it.state}"); Text(it.message); if(it.previousName.isNotBlank()) Text("${it.previousName} → ${it.currentName}") }
   } }
   selected.lastPublication?.let { p -> item { Section("Last publication") { Text("${p.version} · ${p.result}"); Text(p.digest,fontFamily=FontFamily.Monospace); Text(p.commit); Text(p.receivedAt) } } }
  } else {
   if(publishers?.available==false) item { Notice(publishers.reason.ifBlank { "Publisher integration unavailable" },true) }
   items(publishers?.connections.orEmpty(),key={it.id}) { publisher -> OutlinedCard(onClick={onSelect(publisher.id)},modifier=Modifier.fillMaxWidth()) { Column(Modifier.padding(18.dp),verticalArrangement=Arrangement.spacedBy(8.dp)) { Text(publisher.repository.fullName,style=MaterialTheme.typography.titleMedium); Text(if(publisher.attention) "Needs attention · ${publisher.reconciliation?.state ?: publisher.state}" else "Publication delivery verified"); Text(publisher.imageRepository,style=MaterialTheme.typography.bodySmall) } } }
   if(publishers!=null && publishers.connections.isEmpty()) item { Text("No publisher connections configured.") }
  }
  item { OutlinedButton(onClick={val origin=model.api?.origin ?: return@OutlinedButton; context.startActivity(Intent(Intent.ACTION_VIEW,Uri.parse(origin.toString()+"?page=publishers")))}) { Text("Open web management") }; Text("Provisioning, repair and deletion require review in the server’s web management.",style=MaterialTheme.typography.bodySmall) }
 }
}
@Composable private fun SettingsScreen(model: AppModel) {
 var password by remember { mutableStateOf("") }; var expanded by rememberSaveable(model.release?.sourceCommit) { mutableStateOf(false) }; var details by rememberSaveable(model.release?.sourceCommit) { mutableStateOf(false) }
 val context = LocalContext.current
 LazyColumn(Modifier.fillMaxSize().padding(horizontal=20.dp),verticalArrangement=Arrangement.spacedBy(18.dp),contentPadding=PaddingValues(bottom=30.dp)) {
  item { Text("Settings",style=MaterialTheme.typography.headlineLarge) }
  item { Row(Modifier.fillMaxWidth(),horizontalArrangement=Arrangement.SpaceBetween,verticalAlignment=androidx.compose.ui.Alignment.CenterVertically) {
   Text("Current Version: ${BuildConfig.VERSION_NAME}",modifier=Modifier.weight(1f).padding(end=10.dp),style=MaterialTheme.typography.titleMedium,fontWeight=FontWeight.SemiBold)
   OutlinedButton(onClick=model::checkAppUpdate,enabled=!model.updateBusy) { Text("Check now") }
  } }
  if(model.release==null) item {
   Section(model.updateStatus) {
    Text(if(model.updateStatus == "Up to date") "No newer Android version is available." else if(model.updateStatus == "Not checked") "Check for updates when you choose." else if(model.updateBusy) "Checking for a newer Android version…" else "Check again to retry.")
   }
  }
  model.release?.let { release -> item {
   OutlinedCard(Modifier.fillMaxWidth(),colors=CardDefaults.outlinedCardColors(containerColor=Color.White)) { Column(Modifier.padding(18.dp),verticalArrangement=Arrangement.spacedBy(10.dp)) {
    Row(Modifier.fillMaxWidth(),horizontalArrangement=Arrangement.SpaceBetween,verticalAlignment=androidx.compose.ui.Alignment.CenterVertically) {
     Text("Update available",modifier=Modifier.weight(1f).padding(end=8.dp),fontSize=19.sp,fontWeight=FontWeight.SemiBold)
     Text("Services ${release.version}",fontSize=17.sp,fontWeight=FontWeight.SemiBold,color=Accent)
    }
    TextButton(onClick={expanded=!expanded},modifier=Modifier.fillMaxWidth()) { Text("${if(expanded) "⌄" else "›"} What’s new${model.notes?.let { " · ${it.improvements.size+it.fixes.size} changes" } ?: ""}") }
    if(expanded) {
     val notes=model.notes
     if(notes==null) { Text(model.notesError?.let { "Changelog unavailable: $it" } ?: "Loading changelog…"); if(model.notesError!=null) TextButton(onClick=model::retryNotes){Text("Retry changelog")} }
     else {
      if(notes.improvements.isNotEmpty()) { Text("Improvements",fontWeight=FontWeight.Bold,color=Accent); notes.improvements.forEach { Text("• $it") } }
      if(notes.fixes.isNotEmpty()) { Text("Fixes",fontWeight=FontWeight.Bold,color=Accent); notes.fixes.forEach { Text("• $it") } }
      if(notes.improvements.isEmpty() && notes.fixes.isEmpty()) Text("No app-facing changes in this source range.")
      TextButton(onClick={details=!details}){Text("Commit details")}
      if(details) SelectionContainer { Column(verticalArrangement=Arrangement.spacedBy(8.dp)) { Text("${BuildConfig.SOURCE_COMMIT}…${release.sourceCommit}",fontFamily=FontFamily.Monospace,fontSize=12.sp); notes.commits.forEach { Text("${it.sha.take(7)} ${it.subject}",fontSize=13.sp) } } }
     }
    }
    model.downloadProgress?.let { LinearProgressIndicator(progress={it},modifier=Modifier.fillMaxWidth()); Text("Downloading · ${(it*100).toInt()}%") }
    if(model.updateStatus !in listOf("Update available","Downloading…","Ready to install")) Text(model.updateStatus,color=MaterialTheme.colorScheme.error)
    Button(onClick={if(model.downloaded==null) model.downloadUpdate() else model.installUpdate(context)},enabled=!model.updateBusy) { Text(if(model.downloaded==null) "Download update" else "Install update") }
   } }
  } }
  item { Text("Connection",style=MaterialTheme.typography.titleLarge) }
  if(model.api!=null) item { Section("Connected server") { Text(model.api!!.origin.toString()); Text("${model.user?.username.orEmpty()} · Administrator"); OutlinedButton(onClick=model::signOut) { Text("Sign out") } } }
  item { Column(verticalArrangement=Arrangement.spacedBy(12.dp)) {
   OutlinedTextField(value=model.serverInput,onValueChange={model.serverInput=it},label={Text("Server URL")},placeholder={Text("https://your-server")},modifier=Modifier.fillMaxWidth(),singleLine=true,enabled=!model.busy)
   OutlinedTextField(value=model.usernameInput,onValueChange={model.usernameInput=it},label={Text("Username")},modifier=Modifier.fillMaxWidth(),singleLine=true,enabled=!model.busy)
   OutlinedTextField(value=password,onValueChange={password=it},label={Text("Password")},visualTransformation=PasswordVisualTransformation(),modifier=Modifier.fillMaxWidth(),singleLine=true,enabled=!model.busy)
   Button(onClick={val value=password; password=""; model.connect(value)},enabled=!model.busy && !model.restoring && password.isNotBlank() && model.serverInput.isNotBlank() && model.usernameInput.isNotBlank()) { Text(if(model.api==null) "Sign in" else "Replace connection") }
  } }
 }
}
