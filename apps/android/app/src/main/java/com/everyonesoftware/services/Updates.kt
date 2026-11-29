package com.everyonesoftware.services

import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.withContext
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.*
import okhttp3.*
import okhttp3.HttpUrl.Companion.toHttpUrl
import java.io.File
import java.security.MessageDigest
import java.util.concurrent.TimeUnit

@Serializable data class ReleaseManifest(val schemaVersion: Int, val platform: String, val version: String, val versionCode: Int, val sourceCommit: String, val packageId: String, val file: String, val sha256: String, val certificateSha256: String, val tag: String) {
 fun eligible(installed: Int): Boolean {
  require(schemaVersion == 1 && platform == "android" && packageId == "com.everyonesoftware.services")
  require(versionCode in 1..65534 && version == "0.1.$versionCode" && tag == "v$version" && file == "services-android-$version.apk")
  require(Regex("[a-f0-9]{40}").matches(sourceCommit) && listOf(sha256,certificateSha256).all { Regex("[a-f0-9]{64}").matches(it) })
  return versionCode > installed
 }
 val url get() = "https://github.com/everyonesoftware/services/releases/download/$tag/$file"
}
data class CommitNote(val sha: String, val subject: String)
data class ChangeNotes(val improvements: List<String>, val fixes: List<String>, val commits: List<CommitNote>)
fun groupChanges(commits: List<CommitNote>): ChangeNotes {
 val improvements = mutableListOf<String>(); val fixes = mutableListOf<String>()
 commits.forEach { commit ->
  val value = commit.subject.lineSequence().first().removePrefix("[verified] ")
  if (!Regex("^(docs|ci)(\\([^)]*\\))?!?:", RegexOption.IGNORE_CASE).containsMatchIn(value) && !Regex("^[a-z]+\\((windows|web)\\)!?:", RegexOption.IGNORE_CASE).containsMatchIn(value)) {
   val text = value.replace(Regex("^[a-z]+(\\([^)]*\\))?!?:\\s*"), "")
   if (value.startsWith("fix")) fixes += text else improvements += text
  }
 }
 return ChangeNotes(improvements, fixes, commits)
}
class GithubUpdates internal constructor(private val http: OkHttpClient = OkHttpClient.Builder().cookieJar(CookieJar.NO_COOKIES).authenticator(Authenticator.NONE).proxyAuthenticator(Authenticator.NONE).followRedirects(false).followSslRedirects(false).retryOnConnectionFailure(false).callTimeout(120,TimeUnit.SECONDS).build()) {
 private suspend fun fetch(initial: String): Response {
  var url = initial.toHttpUrl()
  repeat(6) {
   require(url.isHttps && url.username.isEmpty() && url.password.isEmpty() && url.port == 443 && url.host in setOf("api.github.com","github.com","release-assets.githubusercontent.com","objects.githubusercontent.com"))
   val response = http.newCall(Request.Builder().url(url).header("User-Agent","Services-Android-Updater").header("Accept","application/vnd.github+json").build()).await()
   if (response.code in setOf(301,302,303,307,308)) { val next = response.header("Location"); response.close(); require(url.host != "api.github.com"); url = requireNotNull(url.resolve(requireNotNull(next))) }
   else { if (!response.isSuccessful) { val code = response.code; response.close(); error("Update request failed ($code)") }; return response }
  }; error("Update redirect limit")
 }
 private suspend fun json(url: String): JsonElement = withContext(Dispatchers.IO) { fetch(url).use { response ->
  val source = requireNotNull(response.body).source(); check(!source.request(4L*1024*1024+1)) { "Update metadata safety limit" }; wire.parseToJsonElement(source.readUtf8())
 } }
 suspend fun latest(installed: Int): ReleaseManifest? {
  val candidates = mutableListOf<Pair<Int,JsonObject>>()
  var complete = false
  for (page in 1..20) {
   val releases = json("https://api.github.com/repos/everyonesoftware/services/releases?per_page=100&page=$page").jsonArray
   releases.forEach { element -> val release = element.jsonObject
    if (release["draft"]?.jsonPrimitive?.boolean == false && release["prerelease"]?.jsonPrimitive?.boolean == false && release["assets"]!!.jsonArray.any { it.jsonObject["name"]!!.jsonPrimitive.content == "services-android-release.json" }) {
     val tag = release["tag_name"]!!.jsonPrimitive.content
     require(Regex("v0\\.1\\.[1-9][0-9]*").matches(tag))
     candidates += tag.substringAfterLast('.').toInt() to release
    }
   }
   if (releases.size < 100) { complete = true; break }
  }
  check(complete) { "Release history incomplete; try again later" }
  val candidate = candidates.maxByOrNull { it.first } ?: error("No published Android release is available yet")
  val tag = candidate.second["tag_name"]!!.jsonPrimitive.content
  val manifest = wire.decodeFromJsonElement<ReleaseManifest>(json("https://github.com/everyonesoftware/services/releases/download/$tag/services-android-release.json"))
  require(manifest.tag == tag); manifest.eligible(installed)
  val names = candidate.second["assets"]!!.jsonArray.map { it.jsonObject["name"]!!.jsonPrimitive.content }
  require(names.count { it == manifest.file } == 1 && names.count { it == manifest.file + ".sha256" } == 1)
  return manifest.takeIf { it.versionCode > installed }
 }
 suspend fun notes(installedSource: String, offered: ReleaseManifest): ChangeNotes {
  require(Regex("[a-f0-9]{40}").matches(installedSource))
  val commits = mutableListOf<CommitNote>(); var total: Int? = null
  for (page in 1..100) {
   val value = json("https://api.github.com/repos/everyonesoftware/services/compare/$installedSource...${offered.sourceCommit}?per_page=100&page=$page").jsonObject
   check(value["status"]!!.jsonPrimitive.content in setOf("ahead","identical")) { "Published source range is not linear" }
   val count = value["total_commits"]!!.jsonPrimitive.int
   check(total == null || total == count); total = count
   val entries = value["commits"]!!.jsonArray
   commits += entries.map { val c = it.jsonObject; CommitNote(c["sha"]!!.jsonPrimitive.content,c["commit"]!!.jsonObject["message"]!!.jsonPrimitive.content) }
   if (commits.size >= count) { check(commits.size == count && commits.distinctBy { it.sha }.size == count); return groupChanges(commits) }
   check(entries.isNotEmpty())
  }; error("Changelog history incomplete")
 }
 suspend fun download(context: Context, release: ReleaseManifest, progress: (Float) -> Unit): File = withContext(Dispatchers.IO) {
  require(release.eligible(BuildConfig.VERSION_CODE))
  val directory = File(context.cacheDir,"updates").apply { mkdirs() }
  val file = File(directory, release.file); file.delete()
  try {
   val checksum = fetch(release.url + ".sha256").use { val source = requireNotNull(it.body).source(); check(!source.request(4097)); source.readUtf8().trim().split(Regex("\\s+")).first() }
   check(checksum == release.sha256) { "Checksum metadata mismatch" }
   fetch(release.url).use { response ->
    val body = requireNotNull(response.body); val total = body.contentLength(); require(total in 1..250L*1024*1024)
    var received = 0L; val hash = MessageDigest.getInstance("SHA-256")
    body.byteStream().use { input -> file.outputStream().use { output -> val buffer = ByteArray(32768); while (true) {
     currentCoroutineContext().ensureActive(); val read = input.read(buffer); if (read == -1) break; received += read; check(received <= total); hash.update(buffer,0,read); output.write(buffer,0,read); progress(received.toFloat()/total)
    } } }
    check(received == total && hash.digest().hex() == release.sha256) { "Downloaded APK checksum mismatch" }
   }
   verifyApk(context,file,release); file
  } catch (e: Throwable) { file.delete(); throw e }
 }
 @Suppress("DEPRECATION") fun verifyApk(context: Context, file: File, release: ReleaseManifest) {
  val flags = if (Build.VERSION.SDK_INT >= 28) PackageManager.GET_SIGNING_CERTIFICATES else PackageManager.GET_SIGNATURES
  val installed = context.packageManager.getPackageInfo(context.packageName,flags)
  val candidate = requireNotNull(context.packageManager.getPackageArchiveInfo(file.path,flags))
  require(candidate.packageName == context.packageName && candidate.versionName == release.version && androidx.core.content.pm.PackageInfoCompat.getLongVersionCode(candidate) == release.versionCode.toLong() && androidx.core.content.pm.PackageInfoCompat.getLongVersionCode(candidate) > androidx.core.content.pm.PackageInfoCompat.getLongVersionCode(installed))
  fun signatures(info: android.content.pm.PackageInfo) = if (Build.VERSION.SDK_INT >= 28) requireNotNull(info.signingInfo).apkContentsSigners else info.signatures
  val current = requireNotNull(signatures(installed)).map { MessageDigest.getInstance("SHA-256").digest(it.toByteArray()).hex() }.toSet()
  val offered = requireNotNull(signatures(candidate)).map { MessageDigest.getInstance("SHA-256").digest(it.toByteArray()).hex() }.toSet()
  require(current.size == 1 && offered == current && offered.single() == release.certificateSha256) { "APK signing identity does not match installed Services" }
 }
 fun install(context: Context, file: File, release: ReleaseManifest) {
  verifyApk(context,file,release)
  if (!context.packageManager.canRequestPackageInstalls()) { context.startActivity(Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,Uri.parse("package:${context.packageName}"))); return }
  context.startActivity(Intent(Intent.ACTION_VIEW).setDataAndType(FileProvider.getUriForFile(context,"${context.packageName}.updates",file),"application/vnd.android.package-archive").addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION))
 }
}
fun ByteArray.hex() = joinToString("") { "%02x".format(it) }
