package io.most.shared

import kotlinx.coroutines.test.runTest
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertTrue

// Exact addresses (graph.md "Exact addresses"): the runner with a fake geocoder and a fake core,
// and the ask-once gate. Fictional addresses only.
class ExactAddressesTest {
    private class FakeQueue(addresses: List<GeocodeRequest>, val batch: Int = 10) : GeocodeQueue {
        val waiting = addresses.toMutableList()
        val stored = mutableListOf<GeocodeAnswer>()
        var pendingCalls = 0
        override suspend fun pending(): List<GeocodeRequest> { pendingCalls++; return waiting.take(batch) }
        override suspend fun put(results: List<GeocodeAnswer>) {
            stored += results
            waiting.removeAll { w -> results.any { it.key == w.key } }
        }
    }

    private class FakeGeocoder(val answers: Map<String, GeocodeOutcome>) : AddressGeocoder {
        val asked = mutableListOf<String>()
        override suspend fun geocode(address: String): GeocodeOutcome { asked += address; return answers[address] ?: GeocodeOutcome.NotFound }
    }

    private fun req(i: Int) = GeocodeRequest("k$i", "$i Example Street, Springfield")

    @Test
    fun looksUpEachAddressOnceAndStoresFoundAndNotFound() = runTest {
        val q = FakeQueue(listOf(req(1), req(2), req(3)))
        val g = FakeGeocoder(mapOf("1 Example Street, Springfield" to GeocodeOutcome.Found(10.0, 20.0)))
        val pauses = mutableListOf<Long>()
        val n = ExactAddressRunner(q, g, unmetered = { true }, pause = { pauses += it }).run()
        assertEquals(3, n)
        assertEquals(listOf(GeocodeAnswer("k1", true, 10.0, 20.0), GeocodeAnswer("k2", false), GeocodeAnswer("k3", false)), q.stored)
        assertEquals(3, g.asked.size)
        // Rate-limited: a pause between lookups.
        assertEquals(listOf(GeocodeSpacingMs, GeocodeSpacingMs), pauses)
    }

    @Test
    fun failedLookupsAreNotStoredAndTriedNextRun() = runTest {
        val q = FakeQueue(listOf(req(1), req(2)))
        val g = FakeGeocoder(mapOf("1 Example Street, Springfield" to GeocodeOutcome.Failed, "2 Example Street, Springfield" to GeocodeOutcome.Failed))
        assertEquals(0, ExactAddressRunner(q, g, unmetered = { true }, pause = {}).run())
        assertTrue(q.stored.isEmpty())
        assertEquals(2, q.waiting.size)
        // The run stops instead of asking the same addresses again.
        assertEquals(2, g.asked.size)
    }

    @Test
    fun onlyOnUnmeteredNetworks() = runTest {
        val q = FakeQueue(listOf(req(1)))
        val g = FakeGeocoder(emptyMap())
        assertEquals(0, ExactAddressRunner(q, g, unmetered = { false }, pause = {}).run())
        assertTrue(g.asked.isEmpty())
        assertEquals(0, q.pendingCalls)
    }

    @Test
    fun smallBatchesWithAPauseAndACapPerRun() = runTest {
        val q = FakeQueue((1..25).map { req(it) }, batch = 10)
        val g = FakeGeocoder(emptyMap())
        val pauses = mutableListOf<Long>()
        val n = ExactAddressRunner(q, g, unmetered = { true }, pause = { pauses += it }, maxPerRun = 15).run()
        assertEquals(15, n)
        assertEquals(10, q.waiting.size)
        assertEquals(1, pauses.count { it == GeocodeBatchPauseMs })
    }

    @Test
    fun stopsWhenWifiGoes() = runTest {
        val q = FakeQueue((1..5).map { req(it) })
        val g = FakeGeocoder(emptyMap())
        var calls = 0
        ExactAddressRunner(q, g, unmetered = { calls++ < 3 }, pause = {}).run()
        assertTrue(g.asked.size < 5)
    }

    @Test
    fun askedOnceOnlyWhenOffUnansweredAndThereAreAddresses() {
        assertTrue(shouldAskExactAddresses(GeocodeStatus(enabled = false, asked = false, addresses = 3)))
        assertFalse(shouldAskExactAddresses(GeocodeStatus(enabled = false, asked = true, addresses = 3)))
        assertFalse(shouldAskExactAddresses(GeocodeStatus(enabled = true, asked = false, addresses = 3)))
        assertFalse(shouldAskExactAddresses(GeocodeStatus(enabled = false, asked = false, addresses = 0)))
        assertFalse(shouldAskExactAddresses(null))
    }

    @Test
    fun theQuestionSaysWhoReceivesTheAddresses() {
        assertTrue("Google" in ExactAddressesText && "never names" in ExactAddressesText && "stay on this phone" in ExactAddressesText)
    }

    @Test
    fun mapDataCarriesExactPoints() {
        val d = MostJson.decodeFromString(GraphMapData.serializer(),
            """{"state":"on","people":{"1":{"id":1,"name":"Alice","lat":1.5,"lon":2.5,"exact":true,"exact_lat":1.51234567,"exact_lon":2.51234567}},
               "geocode":{"enabled":false,"asked":false,"addresses":2,"found":0,"pending":2}}""")
        assertEquals(1.51234567, d.people["1"]!!.exactLat)
        assertTrue(d.people["1"]!!.exact)
        assertEquals(2, d.geocode.addresses)
    }
}
