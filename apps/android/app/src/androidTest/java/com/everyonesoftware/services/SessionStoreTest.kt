package com.everyonesoftware.services

import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.*
import org.junit.Test

class SessionStoreTest {
 @Test fun keystoreRoundtripDoesNotPersistPlaintext() {
  val context = InstrumentationRegistry.getInstrumentation().targetContext
  val store = SessionStore(context)
  val saved = SavedSession("https://example.com", "operator", listOf("services_session=private-token; path=/"))
  store.save(saved)
  assertEquals(saved,store.load())
  val preferences = context.getSharedPreferences("services_session",0)
  assertFalse(preferences.all.values.joinToString().contains("private-token"))
  store.clear(); assertNull(store.load())
 }
}
