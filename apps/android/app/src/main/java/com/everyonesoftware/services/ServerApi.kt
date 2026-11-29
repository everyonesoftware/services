package com.everyonesoftware.services

import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import kotlinx.serialization.encodeToString
import okhttp3.*
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.IOException
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

val wire = Json { ignoreUnknownKeys = true; coerceInputValues = true }
@Serializable data class User(val id: String, val username: String, val role: String)
@Serializable data class Auth(val user: User)
@Serializable data class Credentials(val username: String, val password: String)
@Serializable data class Container(val id: String, val name: String, val state: String, val service: String = "", val image: String = "", val health: String = "", val monitorStatus: String = "", val monitorReason: String = "", val currentDigest: String = "", val proposedDigest: String = "", val updateAvailable: Boolean = false, val updateError: String = "", val healthOutput: String = "", val restartCount: Int = 0, val project: String = "", val monitorSnoozedUntil: String = "")
@Serializable data class Project(val name: String, val status: String, val containers: List<Container> = emptyList(), val updateAvailable: Boolean = false, val updateState: String = "")
@Serializable data class Projects(val projects: List<Project> = emptyList())
@Serializable data class Event(val id: String, val project: String = "", val name: String = "", val kind: String = "", val message: String = "", val time: String = "")
@Serializable data class Incident(val id: String, val project: String, val name: String, val status: String, val reason: String)
@Serializable data class Monitor(val connected: Boolean, val lastChecked: String? = null, val error: String? = null, val incidents: List<Incident> = emptyList(), val events: List<Event> = emptyList())
@Serializable data class Operation(val id: String, val project: String, val action: String, val state: String, val messages: List<String>, val error: String = "", val queuedAt: String = "", val needsAttention: Boolean = false)
@Serializable data class Operations(val operations: List<Operation> = emptyList())
@Serializable data class Repository(val fullName: String, val id: Long = 0)
@Serializable data class Reconciliation(val state: String, val message: String = "", val previousName: String = "", val currentName: String = "")
@Serializable data class Publication(val version: String = "", val digest: String = "", val commit: String = "", val result: String = "", val receivedAt: String = "")
@Serializable data class Publisher(val id: String, val repository: Repository, val imageRepository: String, val state: String, val error: String = "", val configured: Boolean? = null, val credentialAvailable: Boolean? = null, val remoteDisablePending: Boolean = false, val reconciliation: Reconciliation? = null, val lastPublication: Publication? = null) {
 val attention get() = state != "verified" || configured == false || credentialAvailable == false || remoteDisablePending || (reconciliation != null && reconciliation.state != "reconciled")
}
@Serializable data class Publishers(val available: Boolean, val reason: String = "", val connections: List<Publisher> = emptyList())
class ApiFailure(val status: Int, message: String): IOException(message)
class SessionCookies(private val origin: HttpUrl, saved: List<String> = emptyList()): CookieJar {
 private var cookies = saved.mapNotNull { Cookie.parse(origin, it) }
 @Synchronized override fun saveFromResponse(url: HttpUrl, cookies: List<Cookie>) { if (url.host == origin.host && url.port == origin.port && url.scheme == origin.scheme) this.cookies = (this.cookies.filter { old -> cookies.none { it.name == old.name } } + cookies).filter { it.expiresAt > System.currentTimeMillis() } }
 @Synchronized override fun loadForRequest(url: HttpUrl) = if (url.host == origin.host && url.port == origin.port && url.scheme == origin.scheme) cookies.filter { it.matches(url) && it.expiresAt > System.currentTimeMillis() } else emptyList()
 @Synchronized fun export() = cookies.map { it.toString() }
 @Synchronized fun clear() { cookies = emptyList() }
}
class ServerApi(value: String, savedCookies: List<String> = emptyList()) {
 val origin: HttpUrl = value.toHttpUrl().also {
  require(it.username.isEmpty() && it.password.isEmpty() && it.encodedPath == "/" && it.query == null && it.fragment == null) { "Enter a server origin without a path or credentials." }
  require(it.isHttps || (it.scheme == "http" && it.host in setOf("localhost", "127.0.0.1", "::1"))) { "HTTPS is required except loopback testing." }
 }
 val cookies = SessionCookies(origin, savedCookies)
 val http = OkHttpClient.Builder().cookieJar(cookies).followRedirects(false).followSslRedirects(false).retryOnConnectionFailure(false).callTimeout(125, TimeUnit.SECONDS).build()
 suspend fun request(path: String, mutation: Boolean = false, body: String = "{}"): String {
  val url = origin.resolve(path)!!
  require(url.host == origin.host && url.port == origin.port && url.scheme == origin.scheme && path.startsWith("/api/"))
  val builder = Request.Builder().url(url).header("Cache-Control", "no-store")
  if (mutation) builder.header("Origin", origin.toString().removeSuffix("/")).post(body.toRequestBody("application/json".toMediaType()))
  try {
   return kotlinx.coroutines.coroutineScope {
    val call = http.newCall(builder.build())
    val cancellation = launch(start = kotlinx.coroutines.CoroutineStart.UNDISPATCHED) {
     try { kotlinx.coroutines.awaitCancellation() } finally { call.cancel() }
    }
    try {
     kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { call.await().use { response ->
      val text = response.body?.source()?.let { source -> check(!source.request(8L * 1024 * 1024 + 1)) { "Response safety limit exceeded" }; source.readUtf8() }.orEmpty()
      if (response.code == 401) cookies.clear()
      if (!response.isSuccessful) throw ApiFailure(response.code, text.take(1000).ifBlank { "Request failed (${response.code})" })
      text
     } }
    } finally { cancellation.cancel() }
   }
  } catch (error: IOException) { if (mutation && error !is ApiFailure) throw IOException("Outcome unconfirmed. Refresh and inspect Activity before retrying.", error); throw error }
 }
 suspend fun login(username: String, password: String) = wire.decodeFromString<Auth>(request("/api/auth/login", true, wire.encodeToString(Credentials(username, password)))).user
 suspend fun me() = wire.decodeFromString<Auth>(request("/api/auth/me")).user
 suspend fun projects() = wire.decodeFromString<Projects>(request("/api/projects")).projects
 suspend fun monitor() = wire.decodeFromString<Monitor>(request("/api/monitor"))
 suspend fun operations() = wire.decodeFromString<Operations>(request("/api/operations")).operations
 suspend fun publishers() = wire.decodeFromString<Publishers>(request("/api/publishers"))
 suspend fun update(project: String): Operation { val path = origin.newBuilder().addPathSegments("api/projects").addPathSegment(project).addPathSegment("update").build().encodedPath; return wire.decodeFromString<Operation>(request(path, true)).also { check(it.project == project && it.id.isNotBlank() && it.state in setOf("queued", "running", "complete", "error")) { "Invalid operation; inspect Activity before retrying." } } }
 fun cancel() { http.dispatcher.cancelAll() }
}
suspend fun Call.await(): Response = suspendCancellableCoroutine { continuation ->
 continuation.invokeOnCancellation { cancel() }
 enqueue(object: Callback {
  override fun onFailure(call: Call, e: IOException) { if (!continuation.isCancelled) continuation.resumeWithException(e) }
  override fun onResponse(call: Call, response: Response) { if (continuation.isCancelled) response.close() else continuation.resume(response) }
 })
}
