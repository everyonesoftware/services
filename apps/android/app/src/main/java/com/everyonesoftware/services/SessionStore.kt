package com.everyonesoftware.services

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

@Serializable data class SavedSession(val server: String, val username: String, val cookies: List<String>)
class SessionStore(context: Context) {
 private val preferences = context.getSharedPreferences("services_session",Context.MODE_PRIVATE)
 private fun key(): SecretKey {
  val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
  return (store.getKey("services-session-v1",null) as? SecretKey) ?: KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES,"AndroidKeyStore").apply {
   init(KeyGenParameterSpec.Builder("services-session-v1",KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT).setBlockModes(KeyProperties.BLOCK_MODE_GCM).setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).setRandomizedEncryptionRequired(true).build())
  }.generateKey()
 }
 fun save(session: SavedSession) {
  val cipher = Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.ENCRYPT_MODE,key()); updateAAD("services-session-v1".toByteArray()) }
  val encrypted = cipher.doFinal(wire.encodeToString(session).toByteArray())
  check(preferences.edit().putString("iv",Base64.encodeToString(cipher.iv,Base64.NO_WRAP)).putString("payload",Base64.encodeToString(encrypted,Base64.NO_WRAP)).commit())
 }
 fun load(): SavedSession? {
  val payload = preferences.getString("payload",null) ?: return null
  return try {
   val cipher = Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.DECRYPT_MODE,key(),GCMParameterSpec(128,Base64.decode(preferences.getString("iv",null),Base64.NO_WRAP))); updateAAD("services-session-v1".toByteArray()) }
   wire.decodeFromString<SavedSession>(cipher.doFinal(Base64.decode(payload,Base64.NO_WRAP)).toString(Charsets.UTF_8))
  } catch (_: Exception) { clear(); null }
 }
 fun clear() { check(preferences.edit().clear().commit()) }
}
