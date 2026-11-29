package com.everyonesoftware.services

import kotlinx.coroutines.*
import org.junit.Assert.*
import org.junit.Test
import java.net.ServerSocket
import kotlin.concurrent.thread

class HttpThreadTest {
 @Test fun responseBodyCanArriveAfterHeadersWithoutBlockingMainThread() = runBlocking {
  ServerSocket(0,1,java.net.InetAddress.getByName("127.0.0.1")).use { server ->
   val producer = thread {
    server.accept().use { socket ->
     val input = socket.getInputStream().bufferedReader()
     while(input.readLine()?.isNotEmpty()==true) { }
     socket.getOutputStream().write("HTTP/1.1 200 OK\r\nContent-Length: 15\r\nConnection: close\r\n\r\n".toByteArray()); socket.getOutputStream().flush()
     Thread.sleep(300)
     socket.getOutputStream().write("{\"projects\":[]}".toByteArray()); socket.getOutputStream().flush()
    }
   }
   val result = withContext(Dispatchers.Main) { ServerApi("http://127.0.0.1:${server.localPort}").projects() }
   assertTrue(result.isEmpty()); producer.join()
  }
 }
}
