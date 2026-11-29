package com.everyonesoftware.services

import android.graphics.Bitmap
import androidx.compose.ui.test.*
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.lifecycle.ViewModelProvider
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.*
import org.junit.Rule
import org.junit.Test
import java.io.File
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.time.Instant
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.Executors

/** Real loopback HTTP and production model/UI; never connects to a Docker host. */
class NativeFlowTest {
 @get:Rule val compose = createAndroidComposeRule<MainActivity>()
 private fun model() = ViewModelProvider(compose.activity)[AppModel::class.java]
 private fun capture(name: String) {
  compose.waitForIdle()
  val instrumentation = InstrumentationRegistry.getInstrumentation()
  val directory = File(instrumentation.targetContext.getExternalFilesDir(null),"evidence").apply { mkdirs() }
  instrumentation.uiAutomation.takeScreenshot().useBitmap { bitmap -> File(directory,"$name.png").outputStream().use { bitmap.compress(Bitmap.CompressFormat.PNG,100,it) } }
 }
 private fun Bitmap.useBitmap(block: (Bitmap)->Unit) { try { block(this) } finally { recycle() } }
 @Test fun authenticatedInventoryPublisherRoutingScopedLogsAndRevocation() {
  Fixture().use { fixture ->
   compose.waitUntil(30_000) { !model().restoring }
   compose.runOnIdle { model().signOut(); model().serverInput=fixture.origin; model().usernameInput="operator"; model().connect("fixture-only") }
   compose.waitUntil(30_000) { model().snapshot!=null && !model().busy }
   compose.onNodeWithText("Publisher attention").assertExists()
   capture("monitor")
   compose.onNodeWithText("Inspect publisher →").performClick()
   compose.onNodeWithText("Integration needs attention").assertExists()
   compose.onNodeWithText("Reconciliation: awaiting_publication").assertExists()
   capture("publisher")
   compose.onNode(hasText("Monitor") and hasClickAction()).performClick()
   compose.onNodeWithText("Search projects or containers").performScrollTo().performTextInput("fixture-project")
   compose.onNode(hasText("fixture-project") and !hasSetTextAction()).performScrollTo().performClick()
   compose.onNodeWithText("fixture-web").performClick()
   compose.onNodeWithText("Logs",substring=false).performClick()
   compose.waitUntil(30_000) { fixture.paths.any { it.contains("/api/logs?") } }
   compose.waitUntil(30_000) { compose.onAllNodesWithText("initial line",substring=true).fetchSemanticsNodes().isNotEmpty() }
   compose.onNodeWithText("initial line",substring=true).assertExists()
   compose.onNodeWithText("worker: source temporarily unavailable").assertExists()
   compose.onNodeWithText("Load older").performClick()
   compose.waitUntil(30_000) { fixture.paths.any { it.contains("cursor=older-opaque") } }
   compose.onNodeWithText("Follow live").performClick()
   compose.waitUntil(30_000) { fixture.paths.any { it.contains("after=after-page-1") } }
   compose.waitUntil(30_000) { compose.onAllNodesWithText("follow page two",substring=true).fetchSemanticsNodes().isNotEmpty() }
   compose.onNodeWithText("follow page two",substring=true).assertExists()
   compose.onNodeWithText("worker: source temporarily unavailable").assertExists()
   capture("scoped-logs")
   compose.onNodeWithText("Settings").performClick()
   compose.onNodeWithText("Current Version: ${BuildConfig.VERSION_NAME}").assertExists()
   compose.onNodeWithText("Not checked").assertExists()
   capture("settings")
   val original = model().api
   compose.runOnIdle { model().connect("wrong") }
   compose.waitUntil(30_000) { !model().busy }
   assertSame(original,model().api)
   fixture.revoke=true
   compose.runOnIdle { model().refresh() }
   compose.waitUntil(30_000) { model().api==null }
   assertNull(model().snapshot)
   assertTrue(fixture.paths.none { it.endsWith("/update") || it=="/api/updates/check" })
   assertTrue(fixture.failures.isEmpty())
  }
 }
 private class Fixture: AutoCloseable {
  private val server=ServerSocket(0,20,InetAddress.getByName("127.0.0.1"))
  private val executor=Executors.newCachedThreadPool()
  val origin="http://127.0.0.1:${server.localPort}"
  val paths=CopyOnWriteArrayList<String>(); val failures=CopyOnWriteArrayList<String>()
  @Volatile var revoke=false
  init { executor.submit { while(!server.isClosed) try { val socket=server.accept(); executor.submit { serve(socket) } } catch (_: java.io.IOException) { } } }
  private fun serve(socket: Socket) = socket.use {
   val reader=it.getInputStream().bufferedReader(); val request=reader.readLine().split(" "); val path=request[1]; paths+=path
   val headers=mutableMapOf<String,String>(); while(true) { val line=reader.readLine() ?: break; if(line.isEmpty()) break; headers[line.substringBefore(':').lowercase()]=line.substringAfter(':').trim() }
   val chars=CharArray(headers["content-length"]?.toInt() ?: 0); var consumed=0; while(consumed<chars.size) { val n=reader.read(chars,consumed,chars.size-consumed); if(n<0) break; consumed+=n }
   val body=String(chars)
   if(request[0]=="POST" && headers["origin"]!=origin) failures+="Mutation origin mismatch"
   if(path!="/api/auth/login" && headers["cookie"]!="services_session=fixture") failures+="Missing session for ${path.substringBefore('?')}"
   val status=if((path=="/api/auth/login" && body.contains("wrong")) || (revoke && path!="/api/auth/logout")) 401 else 200
   val json=if(status==401) "{\"error\":\"Unauthorized\"}" else when(path.substringBefore('?')) {
    "/api/auth/login","/api/auth/me" -> """{"user":{"id":"operator","username":"operator","role":"admin"}}"""
    "/api/projects" -> """{"projects":[{"name":"fixture-project","status":"running","containers":[{"id":"container-one","name":"fixture-web","state":"running","project":"fixture-project","service":"web","image":"fixture:1","monitorStatus":"healthy"}]}]}"""
    "/api/monitor" -> """{"connected":true,"lastChecked":"${Instant.now()}","error":null,"incidents":[],"events":[]}"""
    "/api/operations" -> """{"operations":[]}"""
    "/api/publishers" -> """{"available":true,"connections":[{"id":"publisher-one","repository":{"fullName":"fixture/repository","id":1},"imageRepository":"ghcr.io/fixture/repository","state":"verified","reconciliation":{"state":"awaiting_publication","message":"Waiting for publication after rename"}}]}"""
    "/api/logs" -> {
     if(!path.contains("container=container-one") || !path.contains("project=fixture-project")) failures+="Log scope mismatch"
     when {
      path.contains("cursor=") -> page("older-id","older line",false,"unused")
      path.contains("after=after-page-1") -> page("new-two","follow page two",false,"after-page-2")
      path.contains("after=after-initial") -> page("new-one","follow page one",false,"after-page-1",true)
      path.contains("after=") -> """{"entries":[],"hasMore":false,"nextAfter":"after-page-2"}"""
      else -> page("initial-id","initial line",true,"after-initial",warning=true)
     }
    }
    else -> "{}"
   }
   val payload=json.toByteArray(); val cookie=if(path=="/api/auth/login" && status==200) "Set-Cookie: services_session=fixture; Path=/; HttpOnly\r\n" else ""
   it.getOutputStream().write("HTTP/1.1 $status Response\r\nContent-Type: application/json\r\n${cookie}Content-Length: ${payload.size}\r\nConnection: close\r\n\r\n".toByteArray()+payload)
  }
  private fun page(id:String,message:String,more:Boolean,after:String,newer:Boolean=false,warning:Boolean=false) = """{"entries":[{"id":"$id","timestamp":"2026-11-19T00:00:00Z","containerId":"container-one","container":"fixture-web","stream":"stdout","message":"$message"}],"hasMore":$more,"nextCursor":"older-opaque","nextAfter":"$after","hasNewer":$newer,"warnings":${if(warning) """[{"container":"worker","message":"source temporarily unavailable"}]""" else "[]"}}"""
  override fun close() { server.close(); executor.shutdownNow() }
 }
}
