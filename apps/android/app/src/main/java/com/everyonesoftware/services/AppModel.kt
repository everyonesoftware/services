package com.everyonesoftware.services

import android.app.Application
import androidx.compose.runtime.*
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.*
import java.io.File

data class Snapshot(val projects: List<Project>, val monitor: Monitor, val operations: List<Operation>, val publishers: Publishers)
data class UpdateReview(val project: Project, val fingerprint: String)
fun Project.fingerprint() = name + ":" + updateState + ":" + containers.joinToString("|") { "${it.id}:${it.state}:${it.currentDigest}:${it.proposedDigest}:${it.updateAvailable}" }
class AppModel(application: Application): AndroidViewModel(application) {
 private val store = SessionStore(application)
 var api by mutableStateOf<ServerApi?>(null); private set
 var user by mutableStateOf<User?>(null); private set
 var snapshot by mutableStateOf<Snapshot?>(null); private set
 var error by mutableStateOf<String?>(null); private set
 var stale by mutableStateOf(false); private set
 var busy by mutableStateOf(false); private set
 val connection get() = monitorConnection(snapshot?.monitor,stale)
 var restoring by mutableStateOf(true); private set
 var review by mutableStateOf<UpdateReview?>(null); private set
 var message by mutableStateOf<String?>(null); private set
 var serverInput by mutableStateOf("")
 var usernameInput by mutableStateOf("")
 private var generation = 0L
 private var operationJob: Job? = null
 private val mutation = kotlinx.coroutines.sync.Mutex()
 private val updater = GithubUpdates()
 var updateStatus by mutableStateOf("Not checked"); private set
 var release by mutableStateOf<ReleaseManifest?>(null); private set
 var notes by mutableStateOf<ChangeNotes?>(null); private set
 var notesError by mutableStateOf<String?>(null); private set
 var updateBusy by mutableStateOf(false); private set
 var downloadProgress by mutableStateOf<Float?>(null); private set
 var downloaded by mutableStateOf<File?>(null); private set
 init {
  viewModelScope.launch {
   val saved = withContext(Dispatchers.IO) { store.load() }
   if (saved != null) {
    serverInput = saved.server; usernameInput = saved.username
    try {
     val candidate = ServerApi(saved.server,saved.cookies)
     val authenticated = candidate.me(); api = candidate; user = authenticated
    } catch (e: Exception) { if (e is CancellationException) throw e; error = "Saved session could not be restored. Sign in again. ${e.message}"; if (e is ApiFailure && e.status == 401) withContext(Dispatchers.IO) { store.clear() } }
   }
   restoring = false
   if (api != null) refresh()
  }
 }
 private fun expire(expected: Long) {
  if (expected != generation) return
  generation++; api?.cancel(); api?.cookies?.clear(); api = null; user = null; snapshot = null; review = null; busy = false; stale = false
  store.clear(); error = "Session expired. Sign in again."
 }
 fun connect(password: String) {
  if (busy || restoring) return
  val expected = generation; val origin = serverInput.trim(); val username = usernameInput.trim()
  busy = true; error = null
  operationJob = viewModelScope.launch {
   try {
    val candidate = ServerApi(origin)
    val authenticated = candidate.login(username,password)
    check(candidate.cookies.export().isNotEmpty()) { "Server did not return a session" }
    if (expected != generation) return@launch
    store.save(SavedSession(candidate.origin.toString(),authenticated.username,candidate.cookies.export()))
    api?.cancel(); generation++; api = candidate; user = authenticated; snapshot = null; review = null; stale = false; busy = false
    refresh()
   } catch (e: Exception) { if (e is CancellationException) throw e; if (expected == generation) { busy = false; error = e.message ?: "Sign in failed" } }
  }
 }
 fun refresh() {
  val client = api ?: return
  if (busy) return
  busy = true; val expected = generation; error = null
  operationJob = viewModelScope.launch {
   try {
    val result = coroutineScope { val projects = async { client.projects() }; val monitor = async { client.monitor() }; val operations = async { client.operations() }; val publishers = async { client.publishers() }; Snapshot(projects.await(),monitor.await(),operations.await(),publishers.await()) }
    if (expected == generation) { snapshot = result; stale = false; review = null; store.save(SavedSession(client.origin.toString(),user!!.username,client.cookies.export())) }
   } catch (e: Exception) { if (e is CancellationException) throw e; if (e is ApiFailure && e.status == 401) expire(expected) else if (expected == generation) { error = e.message ?: "Refresh failed"; stale = true; review = null } }
   finally { if (expected == generation) busy = false }
  }
 }
 fun expired(client: ServerApi) { if (api === client) expire(generation) }
 fun reviewUpdate(project: Project) { if (!busy && !stale && connection == "connected" && canReviewProject(project,snapshot?.operations.orEmpty())) review = UpdateReview(project,project.fingerprint()) }
 fun dismissReview() { review = null }
 fun applyUpdate() {
  val selected = review ?: return; review = null
  mutate { client ->
   val latest = client.projects().singleOrNull { it.name == selected.project.name }
   val operations = client.operations()
   require(monitorConnection(client.monitor(),false) == "connected") { "Monitoring is stale or disconnected. Refresh before updating." }
   require(latest != null && canReviewProject(latest,operations) && latest.fingerprint() == selected.fingerprint) { "Project changed since review. Refresh and review again." }
   val operation = client.update(latest.name)
   if(api === client) message = "Accepted operation ${operation.id}. Inspect Activity for progress."
  }
 }
 fun checkImages() = mutate { it.request("/api/updates/check",true); message = "Image check completed" }
 private fun mutate(action: suspend (ServerApi) -> Unit) {
  val client = api ?: return
  if (busy || connection != "connected") return
  busy = true; val expected = generation; error = null
  operationJob = viewModelScope.launch {
   mutation.lock()
   try { if (expected != generation) return@launch; action(client); if (expected == generation) stale = true }
   catch (e: Exception) { if (e is CancellationException) throw e; if (e is ApiFailure && e.status == 401) expire(expected) else if (expected == generation) { error = e.message; stale = true } }
   finally { mutation.unlock(); if (expected == generation) busy = false }
   if (expected == generation && error == null) refresh()
  }
 }
 fun signOut() {
  val old = api
  generation++; operationJob?.cancel(); old?.cancel(); api = null; user = null; snapshot = null; review = null; stale = false; busy = false; error = null; message = null
  store.clear()
  viewModelScope.launch { try { old?.request("/api/auth/logout",true) } catch (_: Exception) { /* Local session always removed, remote may expire naturally. */ } finally { old?.cookies?.clear() } }
 }
 fun checkAppUpdate() {
  if (updateBusy) return
  updateBusy = true; updateStatus = "Checking…"; release = null; notes = null; notesError = null; downloaded?.delete(); downloaded = null
  viewModelScope.launch {
   try { release = updater.latest(BuildConfig.VERSION_CODE); updateStatus = if (release == null) "Up to date" else "Update available"; release?.let { loadNotes(it) } }
   catch (e: Exception) { if (e is CancellationException) throw e; updateStatus = e.message ?: "Update check failed" }
   finally { updateBusy = false }
  }
 }
 private suspend fun loadNotes(offered: ReleaseManifest) {
  notesError = null
  try { val result = updater.notes(BuildConfig.SOURCE_COMMIT,offered); if (release == offered) notes = result }
  catch (e: Exception) { if (e is CancellationException) throw e; if (release == offered) notesError = e.message ?: "Changelog unavailable" }
 }
 fun retryNotes() { val offered = release ?: return; viewModelScope.launch { loadNotes(offered) } }
 fun downloadUpdate() {
  val offered = release ?: return
  if (updateBusy) return
  updateBusy = true; updateStatus = "Downloading…"; downloadProgress = 0f
  viewModelScope.launch {
   try { val file = updater.download(getApplication(),offered) { value -> viewModelScope.launch { downloadProgress = value } }; if (release == offered) { downloaded = file; updateStatus = "Ready to install" } }
   catch (e: Exception) { if (e is CancellationException) throw e; updateStatus = e.message ?: "Download failed" }
   finally { updateBusy = false; downloadProgress = null }
  }
 }
 fun installUpdate(context: android.content.Context) {
  try { updater.install(context,downloaded ?: return, release ?: return) } catch (e: Exception) { updateStatus = e.message ?: "Installation unavailable" }
 }
}
