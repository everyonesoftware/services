package com.everyonesoftware.services

import android.app.Application
import androidx.compose.runtime.*
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.*
import java.io.File

data class Snapshot(val projects: List<Project>, val monitor: Monitor, val operations: List<Operation>, val publishers: Publishers)
internal data class UpdateReview(val offer: ProjectUpdateOffer, val result: ProjectUpdateReview? = null)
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
 internal var review by mutableStateOf<UpdateReview?>(null); private set
 var message by mutableStateOf<String?>(null); private set
 var serverInput by mutableStateOf("")
 var usernameInput by mutableStateOf("")
 private var generation = 0L
 private var operationJob: Job? = null
 private var reviewJob: Job? = null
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
     install(candidate, candidate.me())
    } catch (e: Exception) { if (e is CancellationException) throw e; error = "Saved session could not be restored. Sign in again. ${e.message}"; if (e is ApiFailure && e.status == 401) withContext(Dispatchers.IO) { store.clear() } }
   }
   restoring = false
   if (api != null) refresh()
  }
 }
 private fun install(client: ServerApi, authenticated: User) {
  api?.let { it.onUnauthorized = null; it.cancel() }
  val expected = ++generation
  dismissReview()
  client.onUnauthorized = {
   viewModelScope.launch(Dispatchers.Main) { expire(client, expected) }
  }
  api = client; user = authenticated
 }
 private fun expire(client: ServerApi, expected: Long) {
  if (api !== client || expected != generation) return
  generation++; operationJob?.cancel(); dismissReview(); client.onUnauthorized = null; client.cancel(); api = null; user = null; snapshot = null; busy = false; stale = false
  store.clear(); message = null; error = "Session expired. Sign in again."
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
    install(candidate, authenticated); snapshot = null; stale = false; busy = false; message = null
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
    if (expected == generation) { snapshot = result; stale = false; store.save(SavedSession(client.origin.toString(),user!!.username,client.cookies.export())) }
   } catch (e: Exception) { if (e is CancellationException) throw e; if (expected == generation && !(e is ApiFailure && e.status == 401)) { error = e.message ?: "Refresh failed"; stale = true } }
   finally { if (expected == generation) busy = false }
  }
 }

 fun reviewUpdate(project: Project) {
  val live = snapshot?.projects?.singleOrNull { it.name == project.name } ?: return
  if (review == null && canReviewProject(live, snapshot?.operations.orEmpty())) fetchReview(ProjectUpdateOffer(project))
 }
 fun retryReview() {
  val previous = review ?: return
  if (previous.result?.state == ProjectReviewState.Unverifiable) fetchReview(previous.offer)
 }
 private fun fetchReview(offer: ProjectUpdateOffer) {
  val client = api ?: return
  if (busy || connection != "connected") return
  val expected = generation
  val pending = UpdateReview(offer)
  review = pending
  reviewJob = viewModelScope.launch {
   try {
    val result = client.reviewProjectUpdate(pending.offer)
    if (expected == generation && api === client && review === pending) review = pending.copy(result = result)
   } catch (failure: ApiFailure) {
    if (failure.status != 401) throw failure // An installed client's observer handles revocation.
   }
  }
 }
 fun dismissReview() { review = null; reviewJob?.cancel(); reviewJob = null }
 fun dismissMessage() { message = null }
 fun applyUpdate() {
  val clientAtReview = api ?: return
  val expected = generation
  val selected = review?.result ?: return
  if (selected.state != ProjectReviewState.Ready || busy || connection != "connected") return
  dismissReview()
  mutate { client ->
   val latest = client.projects().singleOrNull { it.name == selected.projectName }
   val operations = client.operations()
   require(monitorConnection(client.monitor(),false) == "connected") { "Monitoring is stale or disconnected. Refresh before updating." }
   require(selected.matchesLiveProject(latest, operations)) { "Project changed since review. Refresh and review again." }
   currentCoroutineContext().ensureActive()
   if (expected != generation || api !== clientAtReview || client !== clientAtReview) return@mutate
   try {
    val operation = client.update(selected)
    if (expected == generation) message = "Accepted operation ${operation.id}. Inspect Activity for progress."
   } catch (failure: UnconfirmedProjectUpdate) {
    if (expected == generation) message = failure.message // Keep the warning across background/Activity refreshes.
   }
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
   catch (e: Exception) { if (e is CancellationException) throw e; if (e is ApiFailure && e.status == 401) return@launch; if (expected == generation) { error = e.message; stale = true } }
   finally { mutation.unlock(); if (expected == generation) busy = false }
   if (expected == generation && error == null) refresh()
  }
 }
 fun signOut() {
  val old = api
  old?.onUnauthorized = null
  generation++; operationJob?.cancel(); dismissReview(); old?.cancel(); api = null; user = null; snapshot = null; stale = false; busy = false; error = null; message = null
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
