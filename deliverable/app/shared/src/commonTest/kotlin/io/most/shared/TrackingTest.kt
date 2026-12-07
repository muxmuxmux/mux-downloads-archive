package io.most.shared

import androidx.compose.ui.graphics.Color
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFalse
import kotlin.test.assertNotNull
import kotlin.test.assertNull
import kotlin.test.assertSame
import kotlin.test.assertTrue

/** Tracking in the shared UI (tracking.md), with a recording fake core. */
class TrackingTest {
    /** Answers every call with [answers] by method and records what was asked. */
    private class RecordingCore(val answers: Map<String, JsonElement>) : CoreClient {
        val calls = mutableListOf<Pair<String, JsonObject>>()
        override val events: SharedFlow<JsonObject> = MutableSharedFlow()
        override suspend fun call(method: String, params: JsonObject): JsonElement {
            calls += method to params
            return answers[method] ?: throw CoreError("unknown method $method")
        }
    }

    private fun json(s: String): JsonElement = MostJson.parseToJsonElement(s)

    private val fullCard = """
        {"conversation_id":7,"kind":"flight","title":"✈️ AC 848 YYZ → LHR","status":"delayed","status_label":"Delayed 35 min","tone":"warn",
         "stages":[],"stage":-1,
         "rows":[{"label":"Booking code","value":"ABC123","copy":true},{"label":"Seat","value":"23A","copy":false}],
         "links":[{"label":"Check in","url":"https://example.com/checkin","kind":"checkin"}],
         "segments":[{"from_code":"YYZ","from_name":"Toronto","from_detail":"Terminal 1 · Gate D41","to_code":"LHR","to_name":"London Heathrow",
           "to_detail":"Terminal 2","depart":"Fri 12 Dec 18:30","depart_note":"Est. 19:05 (+35 min)","arrive":"Sat 13 Dec 06:40","arrive_note":""}],
         "barcode":{"format":"aztec","data":"M1BOB/ALICE EABC123 YYZLHRAC 0848"},
         "trip":[{"conversation_id":8,"title":"🏨 Hotel Example · 12–15 Dec"}],
         "can_refresh":true,"service_note":"Live updates: AeroAPI · checked 12 min ago","unknown_field":1}
    """.trimIndent()

    private val status = """
        {"enabled":true,"active":3,"deliveries":2,"flights":1,"other":0,
         "backfill":{"state":"done","emails":892,"texts":122,"created":5,"linked":12,"finished_ts":1},
         "checkin_reminder":true,"leave_reminder":false,"leave_minutes":180,
         "delivery_service":"aftership","flight_service":"off",
         "services":[{"id":"aftership","name":"AfterShip","for":"deliveries","has_key":true,"used":3,"budget":50,"month":"2026-11",
           "error":"","free":"About 50 shipments a month","key_help":"Sign in, then Settings → API keys.","http_only":false},
          {"id":"aviationstack","name":"AviationStack","for":"flights","has_key":false,"used":0,"budget":100,"month":"2026-11",
           "error":"","free":"","key_help":"","http_only":true}]}
    """.trimIndent()

    @Test
    fun aFullCardDecodes() {
        val c = MostJson.decodeFromJsonElement<TrackingCard>(json(fullCard))
        assertEquals(7, c.conversationId)
        assertEquals("flight", c.kind)
        assertEquals("Delayed 35 min", c.statusLabel)
        assertEquals(TrackingTone.Warn, trackingTone(c.tone))
        assertEquals(listOf(true, false), c.rows.map { it.copy })
        assertEquals("checkin", c.links.single().kind)
        val s = c.segments.single()
        assertEquals("YYZ", s.fromCode); assertEquals("Terminal 2", s.toDetail); assertEquals("Est. 19:05 (+35 min)", s.departNote)
        assertEquals(BarcodeKind.Aztec, barcodeKind(c.barcode!!.format))
        assertEquals(8, c.trip.single().conversationId)
        assertTrue(c.canRefresh)
        assertEquals(emptyList(), stageStates(c))
    }

    @Test
    fun aMinimalCardDecodesWithDefaults() {
        val c = MostJson.decodeFromJsonElement<TrackingCard>(json("""{"conversation_id":3,"barcode":null}"""))
        assertEquals(3, c.conversationId)
        assertEquals(-1, c.stage)
        assertEquals(TrackingTone.Neutral, trackingTone(c.tone))
        assertNull(c.barcode)
        assertTrue(c.rows.isEmpty() && c.links.isEmpty() && c.segments.isEmpty() && c.trip.isEmpty())
        assertFalse(c.canRefresh)
    }

    @Test
    fun theStatusDecodes() {
        val s = MostJson.decodeFromJsonElement<TrackingStatus>(json(status))
        assertEquals(3, s.active)
        assertEquals("Read 892 emails and 122 texts: 5 created, 12 linked", trackingBackfillLine(s.backfill))
        assertEquals("deliveries", s.services.first().forWhat)
        assertTrue(s.services.first().hasKey)
        assertTrue(s.services.last().httpOnly)
        assertEquals("3 / 50 this month", trackingUsageLine(s.services.first()))
        assertEquals(listOf("off", "aftership"), trackingServiceChoices(s, "deliveries").map { it.first })
        assertEquals(listOf("off", "aviationstack"), trackingServiceChoices(s, "flights").map { it.first })
        // A status without services offers the documented ones.
        assertEquals(listOf("off", "aviationstack", "aeroapi"), trackingServiceChoices(TrackingStatus(), "flights").map { it.first })
        assertEquals(TrackingStatus(), MostJson.decodeFromJsonElement<TrackingStatus>(json("{}")))
    }

    @Test
    fun theBackfillLineSaysWhatItIsDoing() {
        assertEquals("Reading…", trackingBackfillLine(TrackingBackfill(state = "running")))
        assertEquals("Read 1 email and 0 texts: 0 created", trackingBackfillLine(TrackingBackfill(state = "done", emails = 1)))
        assertEquals("Read 1 email and 0 texts: 0 created · found 7 older on the server, 3 new",
            trackingBackfillLine(TrackingBackfill(state = "done", emails = 1, lookbackMatched = 7, lookbackStored = 3)))
    }

    @Test
    fun anUpdateDecodesFromItsItem() {
        val payload = json("""{"source":"email","source_item_id":123,"source_conversation_id":45,"source_native_id":"m1","network":"gmail",
            "sender":"Example Shop","subject":"Your order shipped","authenticated":false,"method":"rules","status":"shipped",
            "status_label":"Shipped","text":"On its way","place":"Ottawa, ON"}""")
        val item = Item(id = 1, kind = "tracking", summary = "Shipped · Your order is on the way", payload = payload)
        val u = assertNotNull(item.trackingUpdate())
        assertEquals(45, u.sourceConversationId)
        assertEquals(false, u.authenticated)
        assertEquals("Ottawa, ON", u.place)
        assertEquals("Open email", trackingSourceAction(u))
        assertEquals("Open text", trackingSourceAction(u.copy(source = "sms")))
        assertNull(trackingSourceAction(u.copy(source = "service")))
        assertNull(trackingSourceAction(u.copy(sourceConversationId = 0)))
        // Other items have no update; a missing authenticated field is not "not verified".
        assertNull(item.copy(kind = "message").trackingUpdate())
        assertNull(Item(id = 2, kind = "tracking", payload = json("{}")).trackingUpdate()!!.authenticated)
    }

    @Test
    fun theStageBarMarksDoneCurrentAndUpcoming() {
        val c = TrackingCard(stages = listOf("Ordered", "Shipped", "In transit", "Out for delivery", "Delivered"), stage = 2)
        assertEquals(listOf(StageState.Done, StageState.Done, StageState.Current, StageState.Upcoming, StageState.Upcoming), stageStates(c))
        assertEquals(StageState.Current, stageState(4, 4))
        assertEquals(List(3) { StageState.Upcoming }, stageStates(TrackingCard(stages = listOf("a", "b", "c"), stage = -1)))
    }

    @Test
    fun barcodeFormatsAreNamedByTheCore() {
        assertEquals(listOf(BarcodeKind.Qr, BarcodeKind.Aztec, BarcodeKind.Pdf417, BarcodeKind.Code128),
            listOf("qr", "aztec", "PDF417", "code128").map { barcodeKind(it) })
        assertNull(barcodeKind("datamatrix"))
        assertTrue(BarcodeKind.Code128.linear)
        assertFalse(BarcodeKind.Qr.linear)
    }

    @Test
    fun theNetworkHasItsOwnLabelGlyphAndColour() {
        assertEquals("Tracking", networkLabel("tracking"))
        assertSame(Glyphs.Parcel, networkGlyph("tracking"))
        assertEquals(Color(0xFF8D6E63), networkColours("tracking")?.background)
    }

    @Test
    fun deliveriesAreShoppingAndTravelIsARailGroupOfTheTrackingChats() {
        val chat = Account(id = "whatsapp:1", kind = "chat", network = "whatsapp")
        val tracking = Account(id = "tracking:device", kind = "tracking", network = "tracking")
        // No tracking chats yet: neither group.
        assertEquals(listOf("net:whatsapp"), railChannels(listOf(tracking, chat)).map { it.key })
        val threads = listOf(Thread("a", trackingType = "deliveries"), Thread("b", trackingType = "flights"), Thread("c", trackingType = "trips"))
        val rail = railChannels(listOf(tracking, chat), threads)
        assertEquals(listOf("net:whatsapp", "trk:flights", "trk:trips", "trk:deliveries"), rail.map { it.key })
        assertEquals(listOf(RailGroup.Chats, RailGroup.Travel, RailGroup.Travel, RailGroup.Shopping), rail.map(::railGroupOf))
        // Travel's own entry filters to every travel type, so its past trips of any kind show.
        val travel = railGroupEntry(RailGroup.Travel, rail.filter { railGroupOf(it) == RailGroup.Travel })
        assertEquals(listOf("flights", "stays", "cars", "rides", "bookings", "trips"), travel.apply(HubFilter()).trackingTypes)
        assertEquals(listOf("b", "c"), threads.filter(travel::matches).map { it.id })
        assertEquals(listOf("a"), threads.filter(DeliveriesChannel::matches).map { it.id })
        // Filtered to them, the hub shows past trips like Tracking did.
        assertEquals(TrackingNetwork, travel.network)
        assertEquals(TrackingNetwork, DeliveriesChannel.network)
    }

    @Test
    fun ridesAreATravelMember() {
        val tracking = Account(id = "tracking:device", kind = "tracking", network = "tracking")
        val ride = Thread("r", trackingType = "rides")
        val rail = railChannels(listOf(tracking), listOf(ride, Thread("f", trackingType = "flights")))
        assertEquals(listOf("trk:flights", "trk:rides"), rail.map { it.key })
        val rides = rail.first { it.key == "trk:rides" }
        assertEquals(RailGroup.Travel, railGroupOf(rides))
        assertEquals("Rides", rides.label)
        assertEquals(listOf("rides"), rides.apply(HubFilter()).trackingTypes)
        // The Travel group's filter takes rides in too.
        assertTrue(railGroupEntry(RailGroup.Travel, rail).matches(ride))
    }

    @Test
    fun theApiCallsTheRightMethods() = runTest {
        val core = RecordingCore(mapOf(
            "tracking.status" to json(status), "tracking.set" to json(status), "tracking.set_key" to json(status),
            "tracking.rescan" to json(status), "tracking.card" to json(fullCard), "tracking.refresh" to json(fullCard),
            "tracking.mark_delivered" to json(fullCard),
        ))
        val api = Api(core)
        assertEquals(3, api.trackingStatus().active)
        api.trackingSet(enabled = false, leaveMinutes = 240, budgets = mapOf("aftership" to 80))
        api.trackingSet(deliveryService = "ship24", flightService = "aeroapi", checkinReminder = false, leaveReminder = true)
        api.trackingSetKey("aftership", "")
        api.trackingRescan()
        assertEquals(7, api.trackingCard(7)?.conversationId)
        assertEquals("ABC123", api.trackingRefresh(7)?.rows?.first()?.value)
        assertEquals(7, api.trackingMarkDelivered(7)?.conversationId)
        assertEquals(listOf("tracking.status", "tracking.set", "tracking.set", "tracking.set_key", "tracking.rescan", "tracking.card", "tracking.refresh",
            "tracking.mark_delivered"), core.calls.map { it.first })
        assertEquals(json("""{"conversation_id":7}"""), core.calls.last().second)
        assertEquals(json("""{"enabled":false,"leave_minutes":240,"budgets":{"aftership":80}}"""), core.calls[1].second)
        assertEquals(json("""{"delivery_service":"ship24","flight_service":"aeroapi","checkin_reminder":false,"leave_reminder":true}"""),
            core.calls[2].second)
        assertEquals(json("""{"service":"aftership","key":""}"""), core.calls[3].second)
        assertEquals(json("{}"), core.calls[4].second)
        assertEquals(json("""{"conversation_id":7}"""), core.calls[5].second)
        assertEquals(json("""{"conversation_id":7}"""), core.calls[6].second)
    }

    @Test
    fun aChatWithoutACardAnswersNull() = runTest {
        val api = Api(RecordingCore(mapOf("tracking.card" to JsonNull)))
        assertNull(api.trackingCard(1))
    }

    @Test
    fun aCoreWithoutTrackingFails() = runTest {
        val api = Api(FakeCore())
        assertTrue(runCatching { api.trackingStatus() }.isFailure)
    }

    @Test
    fun pastTripsAndTripHeadings() {
        assertEquals("Part of Trip to Vienna, Aug 2026", tripHeading("Trip to Vienna, Aug 2026"))
        assertEquals("Part of a trip", tripHeading(""))
        assertEquals("Past (3)", pastTripsLabel(3))
        assertEquals(listOf(180, 365, 730), TrackingLookbackChoices.map { it.first })
        val card = MostJson.decodeFromString<TrackingCard>("""{"conversation_id":4,"kind":"flight","status":"landed","status_label":"Landed","trip_title":"Trip to Vienna, Aug 2026"}""")
        assertEquals("Trip to Vienna, Aug 2026", card.tripTitle)
        val st = MostJson.decodeFromString<TrackingStatus>("""{"enabled":true,"lookback_days":365}""")
        assertEquals(365, st.lookbackDays)
    }

    @Test
    fun aTrackingChatListsItsSourcesThemselves() {
        val items = MostJson.decodeFromString<List<Item>>("""[
            {"id":11,"conversation_id":5,"kind":"email","ts":1000,"summary":"Shipped","via":{"label":"from Amazon.ca email","authenticated":true,"conversation_id":5}},
            {"id":12,"conversation_id":6,"kind":"message","ts":2000,"summary":"UPS: out for delivery","via":{"label":"from 69877 text","authenticated":true,"conversation_id":6}},
            {"id":13,"conversation_id":7,"kind":"email","ts":3000,"summary":"Delivered","via":{"label":"from UPS email","authenticated":false,"conversation_id":7}},
            {"id":14,"conversation_id":9,"kind":"tracking","ts":4000,"summary":"Delivered · Front door","payload":{"source":"service"}}]""")
        assertEquals(listOf("email", "message", "email", "tracking"), items.map { it.kind })
        assertEquals("from Amazon.ca email", items[0].via?.label)
        assertEquals(5L, items[0].via?.conversationId)
        assertFalse(items[2].via!!.authenticated)
        assertNull(items[3].via)
        assertEquals("service", items[3].trackingUpdate()?.source)
    }

    @Test
    fun aTripCardListsItsLegs() {
        val card = MostJson.decodeFromString<TrackingCard>("""{"conversation_id":20,"kind":"trip","title":"🧳 Trip to Vienna, Aug 2026",
            "status":"completed","status_label":"Completed","legs":[
            {"conversation_id":21,"kind":"flight","when":"Sat 1 Aug 18:00","what":"AC 846 YYZ→FRA","code":"QX7K2B","status":"Landed","tone":"good"},
            {"conversation_id":22,"kind":"car","when":"Sun 2 Aug 11:00 – Sat 15 Aug 08:00","what":"Hertz · Vienna Airport (VIE)","code":"K12345678"}]}""")
        assertEquals(2, card.legs.size)
        assertEquals("✈️ AC 846 YYZ→FRA" to "Sat 1 Aug 18:00 · QX7K2B", tripLegLines(card.legs[0]))
        assertEquals("🚗 Hertz · Vienna Airport (VIE)", tripLegLines(card.legs[1]).first)
        assertEquals(22L, card.legs[1].conversationId)
    }

    @Test
    fun theStageBarKeepsLongLabelsAtPhoneWidths() {
        val stages = listOf("Ordered", "Shipped", "In transit", "Out for delivery", "Delivered")
        // 360 dp with the rail open: 360 - 64 (rail) - 16 (card margins) - 24 (card padding) = 256 dp.
        assertEquals(stages, stageBarLabels(stages, 256f))
        // Narrower than 44 dp a column, the short forms.
        val narrow = stageBarLabels(stages, 200f)
        assertEquals("Out", narrow[3])
        assertEquals(stages.size, narrow.size)
        // The line's row has a fixed height, whatever the labels below.
        assertEquals(16f, StageBarDotRow.value)
    }

    @Test
    fun theCollapsedLinePerKind() {
        val delivery = TrackingCard(kind = "delivery", title = "📦 Amazon: Wool Socks",
            brief = TrackingBrief(lead = "Amazon: Wool Socks", status = "In transit", `when` = "ETA Tue 8 Dec", progress = 0.6))
        assertEquals("Amazon: Wool Socks · In transit · ETA Tue 8 Dec", collapsedLine(delivery))
        val flight = TrackingCard(kind = "flight", brief = TrackingBrief(lead = "AC 856 YYZ→LHR", `when` = "Fri 09:40", status = "On time", extra = "Gate D41"))
        assertEquals("AC 856 YYZ→LHR · Fri 09:40 · Gate D41", collapsedLine(flight))
        val delayed = TrackingCard(kind = "flight", brief = TrackingBrief(lead = "AC 856 YYZ→LHR", `when` = "Fri 10:15", status = "Delayed 35 min"))
        assertEquals("AC 856 YYZ→LHR · Fri 10:15", collapsedLine(delayed))
        val trip = TrackingCard(kind = "trip", brief = TrackingBrief(lead = "Trip to Vienna", `when` = "1–15 Aug", extra = "Next: OS 71 VIE→YYZ Sat 15 Aug 10:30"))
        assertEquals("Trip to Vienna · 1–15 Aug", collapsedLine(trip))
        val hotel = TrackingCard(kind = "lodging", brief = TrackingBrief(lead = "Hotel Example", `when` = "1–15 Aug", status = "Confirmed"))
        assertEquals("Hotel Example · 1–15 Aug · Confirmed", collapsedLine(hotel))
        // Empty parts are dropped, never a dangling separator; with nothing, the title.
        assertEquals("📦 Delivery", collapsedLine(TrackingCard(kind = "delivery", title = "📦 Delivery")))
        // One line: no line breaks, whatever the width (the text itself ends in … when it does not fit).
        assertFalse('\n' in collapsedLine(flight))
    }

    @Test
    fun thePinnedCardStartsCollapsedAndBackClosesIt() {
        val state = TrackingPillState()
        assertFalse(state.expanded)
        assertFalse(state.collapse(), "Back is not used up while collapsed")
        state.toggle()
        assertTrue(state.expanded)
        assertTrue(state.collapse(), "Back collapses an open card")
        assertFalse(state.expanded)
        state.toggle(); state.toggle()
        assertFalse(state.expanded)
        assertEquals(64f, TrackingPillClearance.value)
    }

    @Test
    fun theBriefDecodes() {
        val card = MostJson.decodeFromString<TrackingCard>("""{"kind":"delivery","brief":{"lead":"Amazon","status":"Shipped","progress":0.4,
            "copy_value":"1Z999AA10123456784","copy_label":"Tracking number","track_url":"https://www.ups.com/track?tracknum=1Z999AA10123456784","track_label":"Track on UPS"}}""")
        assertEquals("1Z999AA10123456784", card.brief.copyValue)
        assertEquals("Track on UPS", card.brief.trackLabel)
        assertEquals(0.4, card.brief.progress)
    }

    @Test
    fun groupingAndFoldingSettingsDecode() {
        val card = MostJson.decodeFromString<TrackingCard>("""{"kind":"delivery","grouped_automatically":true}""")
        assertTrue(card.groupedAutomatically)
        assertFalse(MostJson.decodeFromString<TrackingCard>("""{"kind":"delivery"}""").groupedAutomatically)
        val marked = MostJson.decodeFromString<TrackingCard>("""{"kind":"delivery","marked_delivered":true,"can_mark_delivered":false}""")
        assertTrue(marked.markedDelivered && !marked.canMarkDelivered)
        assertTrue(MostJson.decodeFromString<TrackingCard>("""{"kind":"delivery","can_mark_delivered":true}""").canMarkDelivered)
        val st = MostJson.decodeFromString<TrackingStatus>("""{"enabled":true}""")
        assertFalse(st.showTrackedSeparately, "tracked emails fold into their chat by default")
        assertTrue(MostJson.decodeFromString<TrackingStatus>("""{"show_tracked_separately":true}""").showTrackedSeparately)
    }

    @Test
    fun ridesAreATrackingKind() {
        val ride = TrackingCard(kind = "ride", brief = TrackingBrief(lead = "Uber · 100 Example Street → Toronto Pearson", `when` = "Fri 19:41",
            status = "Completed", extra = "CA$23.45"))
        assertEquals("Uber · 100 Example Street → Toronto Pearson · Fri 19:41 · Completed · CA$23.45", collapsedLine(ride))
        assertEquals("🚕", tripLegIcon("ride"))
        assertTrue(TrackingSearchTypes.any { it.first == "rides" && it.second == "Rides" })
        assertSame(SearchGlyphs.Taxi, SearchGlyphs.of("rides"))
        val st = MostJson.decodeFromString<TrackingStatus>("""{"rides":2,"ride_reminder":false}""")
        assertEquals(2, st.rides)
        assertFalse(st.rideReminder)
    }

    @Test
    fun theFlightChipPerState() {
        val dep = 1_800_000_000_000L
        val arr = dep + 7 * 3_600_000L
        fun chip(status: String, now: Long, delay: Int = 0, gate: Boolean = false) =
            flightChip(TrackingCard(kind = "flight", status = status,
                brief = TrackingBrief(departTs = dep, arriveTs = arr, delayMin = delay, gateChanged = gate, checkinHours = 24)), now)
        assertEquals(FlightState.Scheduled, chip("scheduled", dep - 48 * 3_600_000L).state)
        assertEquals("On time", chip("on_time", dep - 48 * 3_600_000L).label)
        assertEquals(FlightState.CheckinOpen, chip("scheduled", dep - 20 * 3_600_000L).state)
        assertEquals(FlightState.GateChange, chip("scheduled", dep - 3_600_000L, gate = true).state)
        val delayed = chip("delayed", dep - 3_600_000L, delay = 45)
        assertEquals(FlightState.Delayed, delayed.state)
        assertEquals("Delayed +45 min", delayed.label)
        assertEquals(TrackingTone.Warn, delayed.tone)
        assertEquals(FlightState.Delayed, chip("on_time", dep - 3_600_000L, delay = 20).state)
        assertEquals(FlightState.Boarding, chip("boarding", dep - 600_000L).state)
        assertEquals(FlightState.InTheAir, chip("departed", dep + 3_600_000L).state)
        assertEquals(FlightState.InTheAir, chip("scheduled", dep + 3_600_000L).state, "between departure and arrival it is in the air")
        assertEquals(FlightState.Landed, chip("scheduled", arr + 60_000L).state)
        val cancelled = chip("cancelled", dep - 3_600_000L)
        assertEquals(FlightState.Cancelled, cancelled.state)
        assertEquals(TrackingTone.Bad, cancelled.tone)
        // The plane moves along the line by elapsed time.
        val b = TrackingBrief(departTs = dep, arriveTs = arr)
        assertEquals(0f, flightProgress(b, dep - 1))
        assertEquals(0.5f, flightProgress(b, dep + (arr - dep) / 2))
        assertEquals(1f, flightProgress(b, arr + 1))
        assertEquals(0f, flightProgress(TrackingBrief(), dep))
    }

    @Test
    fun theMiniStageGraphPositions() {
        assertEquals(listOf(0f, 0.25f, 0.5f, 0.75f, 1f), (0 until 5).map { stageFraction(it, 5) })
        assertEquals(1f, stageFraction(9, 5), "clamped to the last stage")
        assertEquals(0f, stageFraction(0, 1))
        assertEquals(listOf(StageState.Done, StageState.Done, StageState.Current, StageState.Upcoming, StageState.Upcoming),
            (0 until 5).map { stageState(it, 2) })
        assertEquals(10f, MiniStageGraphHeight.value)
    }

    @Test
    fun anOrderCardDecodesWithItsParcelsAndReturnWindow() {
        val card = MostJson.decodeFromString<TrackingCard>("""{"conversation_id":7,"kind":"order","title":"🛍️ Amazon: Wool Socks",
            "status":"delivered","status_label":"Delivered","legs":[{"conversation_id":8,"kind":"delivery","what":"UPS",
            "code":"1Z999AA10123456784","status":"Delivered","tone":"good","when":"Delivered Thu 3 Dec"}],
            "return_by":1767000000000,"return_estimated":true,"reply_conversation_id":9}""")
        assertEquals(8L, card.legs.single().conversationId)
        assertEquals("📦 UPS" to "Delivered Thu 3 Dec · 1Z999AA10123456784", tripLegLines(card.legs.single()))
        assertEquals("Parcel", orderParcelsHeading(1))
        assertEquals("2 parcels", orderParcelsHeading(2))
        assertTrue(card.returnEstimated)
        assertEquals(9L, card.replyConversationId)
        assertEquals(3L, MostJson.decodeFromString<TrackingCard>("""{"kind":"delivery","order_conversation_id":3}""").orderConversationId)
        val st = MostJson.decodeFromString<TrackingStatus>("""{"return_window_reminder":true}""")
        assertTrue(st.returnWindowReminder)
        assertFalse(st.priceWatch)
        assertFalse(st.productPictures)
        assertTrue(MostJson.decodeFromString<TrackingStatus>("""{"product_pictures":true}""").productPictures)
    }

    @Test
    fun ordersAndReturnsAreSearchChips() {
        assertEquals(listOf("orders", "returns"), searchChips(listOf("orders", "returns")).map { it.first }.filter { it in setOf("orders", "returns") })
        assertSame(Glyphs.Tag, SearchGlyphs.of("orders"))
        assertTrue(TrackingSearchTypes.any { it.first == "returns" && it.second == "Returns" })
    }
}
