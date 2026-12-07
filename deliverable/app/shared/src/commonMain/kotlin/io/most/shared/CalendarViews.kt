package io.most.shared

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateCentroid
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.InlineTextContent
import androidx.compose.foundation.text.appendInlineContent
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DatePickerDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.platform.LocalViewConfiguration
import androidx.compose.ui.platform.ViewConfiguration
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.Placeholder
import androidx.compose.ui.text.PlaceholderVerticalAlign
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.DpSize
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import kotlin.math.ceil
import kotlin.math.roundToInt

@Composable
internal fun CalendarAgenda(
    events: List<CalendarOccurrence>,
    zone: String,
    start: Long,
    now: Long,
    onOpen: (CalendarOccurrence) -> Unit,
    calendars: Map<String, WorkspaceCalendar>,
    searching: Boolean = false,
    bottomSpacing: Dp = CalendarBrowseBottomSpacing,
) {
    if (events.isEmpty()) {
        CalendarMessage(if (searching) "No matching calendar items" else "No events or deliveries in this period")
        return
    }
    val grouped = remember(events, start, zone, searching) {
        events.groupBy { event -> calendarDay(event.start, zone).let { if (searching) it else maxOf(start, it) } }
    }
    val today = calendarDay(now, zone)
    LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(start = 12.dp, end = 12.dp, bottom = if (searching) 10.dp else bottomSpacing)) {
        grouped.forEach { (day, list) ->
            item(key = "day/$day") {
                Text(
                    if (day == today) "Today · ${calendarDayHeading(day)}" else calendarDayHeading(day),
                    style = MaterialTheme.typography.titleMedium,
                    modifier = Modifier.padding(start = 8.dp, top = 20.dp, bottom = 6.dp),
                )
            }
            val before = if (searching || day != today) list.size else {
                list.indexOfFirst { !it.allDay && it.start >= now }.let { if (it < 0) list.size else it }
            }
            items(list.take(before), key = { it.key }) { event ->
                AgendaRow(event, zone, calendars[event.calendarId]) { onOpen(event) }
            }
            if (!searching && day == today) item("now/$day") { ScheduleNow(now, zone) }
            items(list.drop(before), key = { it.key }) { event ->
                AgendaRow(event, zone, calendars[event.calendarId]) { onOpen(event) }
            }
        }
    }
}

@Composable
private fun ScheduleNow(now: Long, zone: String) {
    Row(Modifier.fillMaxWidth().padding(vertical = 7.dp), verticalAlignment = Alignment.CenterVertically) {
        Text("Now · ${calendarTimeLabel(now, zone)}", color = MaterialTheme.colorScheme.primary,
            style = MaterialTheme.typography.labelSmall, modifier = Modifier.padding(horizontal = 8.dp))
        HorizontalDivider(Modifier.weight(1f), color = MaterialTheme.colorScheme.primary.copy(alpha = .5f))
    }
}

@Composable
private fun AgendaRow(event: CalendarOccurrence, zone: String, calendar: WorkspaceCalendar?, onOpen: () -> Unit) {
    val accent = calendarItemColor(event.calendarId, calendar)
    Surface(modifier = Modifier.padding(vertical = 3.dp).fillMaxWidth(), color = MaterialTheme.colorScheme.surfaceContainerLow,
        shape = RoundedCornerShape(10.dp), onClick = onOpen) {
        Row(Modifier.padding(horizontal = 10.dp, vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
            Box(Modifier.width(3.dp).height(32.dp).clip(RoundedCornerShape(2.dp)).background(accent))
            Column(Modifier.width(79.dp).padding(start = 8.dp)) {
                Text(if (event.allDay) (if (event.isDelivery) "Date only" else "All day") else calendarTimeLabel(event.start, zone),
                    style = MaterialTheme.typography.labelMedium)
                if (!event.allDay) Text(calendarTimeLabel(event.effectiveEnd, zone), style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            Column(Modifier.weight(1f)) {
                if (event.isDelivery) Text("Delivery estimate", style = MaterialTheme.typography.labelSmall, color = accent)
                Text(calendarDeliveryTitle(event.label, event.isDelivery), inlineContent = calendarDeliveryIcon(),
                    style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.SemiBold,
                    textDecoration = if (event.cancelled) TextDecoration.LineThrough else TextDecoration.None,
                    maxLines = 2, overflow = TextOverflow.Ellipsis)
                if (event.location.isNotBlank()) {
                    Text(event.location, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                        maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
        }
    }
}

@Composable
internal fun CalendarMonth(
    dates: LongRange, selected: Long, today: Long, events: List<CalendarOccurrence>,
    calendars: Map<String, WorkspaceCalendar>, zone: String,
    onChooseDay: (Long) -> Unit, onOpenEvent: (CalendarOccurrence) -> Unit,
    bottomSpacing: Dp = CalendarBrowseBottomSpacing, move: CalendarMoveState? = null,
) {
    val currentMonth = calendarDateParts(selected).month
    val surface = remember(dates) { CalendarMoveSurface() }
    val density = LocalDensity.current
    val rtl = LocalLayoutDirection.current == LayoutDirection.Rtl
    val rowHeight = 90.dp
    val rowPixels = with(density) { rowHeight.roundToPx().toFloat() }
    val bottomInset = with(density) { bottomSpacing.toPx() }
    val target: (Offset) -> CalendarMoveTarget? = {
        calendarMoveTarget(it, surface.content?.size?.width?.toFloat() ?: 0f, dates,
            rowPixels, dates.count() / 7, 7, rtl = rtl)
    }
    Column(Modifier.fillMaxSize().padding(horizontal = 8.dp)) {
        CalendarWeekLabels()
        Box(Modifier.fillMaxWidth().weight(1f).onGloballyPositioned { surface.viewport = it }) {
            Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState())) {
                Column(Modifier.fillMaxWidth().onGloballyPositioned { surface.content = it }) {
                    for (weekStart in dates step 7) {
                        val week = weekStart until weekStart + 7
                        val bars = remember(events, week, zone) { calendarBars(events, week, zone) }
                        BoxWithConstraints(Modifier.fillMaxWidth().height(rowHeight)) {
                            val cell = maxWidth / 7
                            Row(Modifier.fillMaxSize()) {
                                for (day in week) {
                                    val part = calendarDateParts(day)
                                    val overflow = bars.count { bar -> bar.lane >= 3 && (day - weekStart).toInt() in bar.first until bar.first + bar.length }
                                    Column(
                                        Modifier.weight(1f).height(rowHeight)
                                            .then(if (surface.preview?.day == day) Modifier.background(
                                                MaterialTheme.colorScheme.primary.copy(alpha = .22f)
                                            ) else Modifier)
                                            .border(0.5.dp, MaterialTheme.colorScheme.outlineVariant)
                                            .clickable { onChooseDay(day) }
                                            .semantics { contentDescription = calendarDayHeading(day) },
                                        horizontalAlignment = Alignment.CenterHorizontally,
                                    ) {
                                        Box(Modifier.padding(top = 2.dp)) {
                                            if (part.month != currentMonth && day != today) Text(part.day.toString(),
                                                style = MaterialTheme.typography.labelSmall,
                                                color = MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = .6f),
                                                modifier = Modifier.padding(top = 4.dp))
                                            else CalendarDayLabel(day, today)
                                        }
                                        Spacer(Modifier.weight(1f))
                                        if (overflow > 0) Text("+$overflow", style = MaterialTheme.typography.labelSmall,
                                            modifier = Modifier.padding(bottom = 1.dp), color = MaterialTheme.colorScheme.onSurfaceVariant)
                                    }
                                }
                            }
                            for (bar in bars.filter { it.lane < 3 }) {
                                CalendarStrip(bar.event, calendars[bar.event.calendarId],
                                    Modifier.offset(x = cell * bar.first, y = 28.dp + 16.dp * bar.lane)
                                        .width(cell * bar.length).padding(horizontal = 2.dp).height(15.dp)
                                        .calendarMoveDrag(bar.event, calendars[bar.event.calendarId], move, surface, zone, bottomInset, target),
                                    onClick = { onOpenEvent(bar.event) })
                            }
                        }
                    }
                }
                Spacer(Modifier.height(bottomSpacing))
            }
        }
    }
}

@Composable
private fun CalendarWeekLabels() {
    Row(Modifier.fillMaxWidth()) {
        for (weekday in CalendarWeekdays) Box(Modifier.weight(1f).height(26.dp), contentAlignment = Alignment.Center) {
            Text(weekday.take(2), style = MaterialTheme.typography.labelSmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
internal fun CalendarDatePicker(
    displayedMonth: Long, day: Long, today: Long, zone: String, events: List<CalendarOccurrence>,
    calendars: Map<String, WorkspaceCalendar>,
    onMonth: (Long) -> Unit, onChoose: (Long) -> Unit, onDismiss: () -> Unit,
) {
    val displayed = calendarDateParts(displayedMonth)
    val month = displayed.month
    val dates = calendarViewDates(CalendarView.Month, displayedMonth)
    var choosingYear by remember { mutableStateOf(false) }
    val goBack = { if (choosingYear) choosingYear = false else onDismiss() }
    AlertDialog(onDismissRequest = goBack, title = { Text(if (choosingYear) "Choose year" else "Choose date") },
        text = {
            Column {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    if (!choosingYear) CalendarArrow(false, "Previous month") { onMonth(calendarShiftMonth(displayedMonth, -1)) }
                    Text(CalendarMonths[month - 1], modifier = Modifier.weight(1f),
                        style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    TextButton(
                        onClick = { choosingYear = !choosingYear },
                        modifier = Modifier.semantics {
                            contentDescription = if (choosingYear) "Show days for ${displayed.year}"
                                else "Choose year, ${displayed.year}"
                        },
                    ) {
                        Text(displayed.year.toString())
                        Icon(Glyphs.ArrowDown, contentDescription = null, modifier = Modifier.padding(start = 4.dp).size(14.dp))
                    }
                    if (!choosingYear) CalendarArrow(true, "Next month") { onMonth(calendarShiftMonth(displayedMonth, 1)) }
                }
                if (choosingYear) {
                    val years = DatePickerDefaults.YearRange
                    CalendarYears(displayed.year, years) { year ->
                        onMonth(calendarMonthInYear(displayedMonth, year))
                        choosingYear = false
                    }
                    return@Column
                }
                CalendarWeekLabels()
                for (week in dates step 7) {
                    Row(Modifier.fillMaxWidth()) {
                        for (date in week until week + 7) {
                            val colors = remember(events, date, zone) {
                                events.filter { calendarOnDay(it, date, zone) }.map { it.calendarId }.distinct().take(3)
                            }
                            Column(
                                Modifier.weight(1f).height(40.dp).clip(RoundedCornerShape(8.dp))
                                    .clickable { onChoose(date) }
                                    .semantics { contentDescription = calendarDayHeading(date) },
                                horizontalAlignment = Alignment.CenterHorizontally,
                            ) {
                                val dateParts = calendarDateParts(date)
                                if (dateParts.month != month && date != day && date != today) {
                                    Text(dateParts.day.toString(), style = MaterialTheme.typography.labelSmall,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = .6f),
                                        modifier = Modifier.padding(top = 5.dp, bottom = 3.dp))
                                } else CalendarDayLabel(date, today, selected = date == day)
                                Row(horizontalArrangement = Arrangement.spacedBy(2.dp)) {
                                    for (calendarId in colors) Box(
                                        Modifier.size(4.dp).clip(CircleShape).background(calendarItemColor(calendarId, calendars[calendarId])),
                                    )
                                }
                            }
                        }
                    }
                }
            }
        },
        confirmButton = { TextButton(onClick = { onChoose(today) }) { Text("Today") } },
        dismissButton = { TextButton(onClick = goBack) { Text(if (choosingYear) "Back" else "Close") } },
    )
}

@Composable
private fun CalendarYears(selectedYear: Int, years: IntRange, onSelect: (Int) -> Unit) {
    val first = (selectedYear - years.first - 2).coerceIn(0, (years.count() - 1).coerceAtLeast(0))
    LazyColumn(Modifier.fillMaxWidth().heightIn(max = 280.dp), state = rememberLazyListState(first)) {
        items(years.count(), key = { years.first + it }) { index ->
            val year = years.first + index
            TextButton(
                onClick = { onSelect(year) },
                modifier = Modifier.fillMaxWidth().semantics { selected = year == selectedYear },
            ) {
                Text(year.toString(), fontWeight = if (year == selectedYear) FontWeight.Bold else FontWeight.Normal)
            }
        }
    }
}

@Composable
private fun CalendarStrip(
    event: CalendarOccurrence, calendar: WorkspaceCalendar?, modifier: Modifier, onClick: () -> Unit,
) {
    val accent = calendarItemColor(event.calendarId, calendar)
    val shape = RoundedCornerShape(3.dp)
    Row(modifier.clip(shape).background(accent.copy(alpha = .17f)).clickable(onClick = onClick)
        .then(if (event.isDelivery) Modifier.semantics { contentDescription = "Delivery estimate, ${event.label}" } else Modifier),
        verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.width(2.dp).height(13.dp).background(accent))
        Text(calendarDeliveryTitle(event.label, event.isDelivery), inlineContent = calendarDeliveryIcon(),
            modifier = Modifier.padding(horizontal = 2.dp),
            style = MaterialTheme.typography.labelSmall, maxLines = 1, softWrap = false, overflow = TextOverflow.Clip,
            textDecoration = if (event.cancelled) TextDecoration.LineThrough else TextDecoration.None)
    }
}

@Composable
internal fun CalendarTimeGrid(
    days: LongRange, today: Long, now: Long, zone: String, events: List<CalendarOccurrence>,
    calendars: Map<String, WorkspaceCalendar>, onOpen: (CalendarOccurrence) -> Unit,
    bottomSpacing: Dp = CalendarBrowseBottomSpacing, move: CalendarMoveState? = null,
    draft: CalendarGridDraft? = null, onDraft: ((CalendarGridDraft) -> Unit)? = null,
    onExpandDraft: (() -> Unit)? = null,
) {
    val baseHourHeight = 52.dp
    var scale by rememberSaveable { mutableFloatStateOf(1f) }
    val hourHeight = baseHourHeight * scale
    val density = LocalDensity.current
    val rtl = LocalLayoutDirection.current == LayoutDirection.Rtl
    val allDayMoves = remember(days) { CalendarMoveSurface() }
    val timedMoves = remember(days) { CalendarMoveSurface() }
    val bottomInset = with(density) { bottomSpacing.toPx() }
    val timedLabelStyle = MaterialTheme.typography.labelSmall
    val measureText = rememberTextMeasurer()
    val titleLinePixels = measureText.measure(
        AnnotatedString("Ag"), style = timedLabelStyle.copy(fontWeight = FontWeight.SemiBold), maxLines = 1,
    ).size.height
    val titleLineHeight = with(density) { titleLinePixels.toDp() }
    val minimumHeight = maxOf(24.dp, titleLineHeight + 4.dp)
    val minimumDisplayMinutes = ceil((minimumHeight / hourHeight) * 60).toInt()
    val labelWidth = 40.dp
    val verticalLine = MaterialTheme.colorScheme.outlineVariant
    val dayCount = days.count()
    val nowParts = zoneParts(now, zone)
    val todayColumn = (today - days.first).toInt().takeIf { it in 0 until dayCount }
    val spanning = remember(events, zone) { events.filter { it.allDay || !it.isDelivery && calendarSpansDays(it, zone) } }
    val bars = remember(spanning, days, zone) { calendarBars(spanning, days, zone) }
    val lanes = (bars.maxOfOrNull { it.lane } ?: -1) + 1
    val timed = remember(events, spanning, days, zone, minimumDisplayMinutes) {
        val timedEvents = events - spanning.toSet()
        days.associateWith { day ->
            calendarTimed(timedEvents.mapNotNull { event -> calendarTimedDayPart(event, day, zone) }, zone, minimumDisplayMinutes)
        }
    }
    val blocks = timed.values.flatten()
    val gridMinutes = maxOf(24 * 60, blocks.maxOfOrNull { it.displayEnd } ?: 0)
    val gridHeight = hourHeight * (gridMinutes / 60f)
    val lastStartMinute = blocks.maxOfOrNull { it.start } ?: 0
    val firstTime = (blocks.minOfOrNull { it.start } ?: 9 * 60) / 60
    val viewConfiguration = LocalViewConfiguration.current
    // The visual boxes already reserve separate hit areas. Touch expansion into a neighbouring
    // box can make a click between short appointments pick the wrong one.
    val eventTargets = remember(viewConfiguration) {
        object : ViewConfiguration by viewConfiguration {
            override val minimumTouchTargetSize = DpSize.Zero
        }
    }
    val initialHour = maxOf(0, minOf(firstTime, nowParts.hour.takeIf { todayColumn != null } ?: firstTime) - 1)
    val scroll = rememberScrollState(with(density) { (baseHourHeight * initialHour).roundToPx() })
    var viewportHeight by remember { mutableIntStateOf(0) }
    var measuredGridHeight by remember { mutableIntStateOf(0) }
    var pendingScroll by remember { mutableStateOf<Float?>(null) }
    val gridHeightPixels = with(density) { gridHeight.roundToPx() }
    // The scroll limit grows with the new grid. Apply the anchor only once it has been measured.
    LaunchedEffect(pendingScroll, measuredGridHeight, gridHeightPixels) {
        val offset = pendingScroll ?: return@LaunchedEffect
        if (measuredGridHeight == gridHeightPixels) {
            scroll.scrollTo(offset.roundToInt())
            if (pendingScroll == offset) pendingScroll = null
        }
    }
    val zoomGrid by rememberUpdatedState { factor: Float, oldCentroid: Float, newCentroid: Float ->
        val next = calendarGridScale(scale, factor)
        if (next != scale || oldCentroid != newCentroid) {
            val offset = calendarGridAnchor(scale, next, pendingScroll ?: scroll.value.toFloat(), oldCentroid, newCentroid)
            val nextHourHeight = baseHourHeight * next
            val nextMinimumMinutes = ceil((minimumHeight / nextHourHeight) * 60).toInt()
            val nextGridMinutes = maxOf(24 * 60, lastStartMinute + nextMinimumMinutes)
            val contentHeight = with(density) {
                (nextHourHeight * (nextGridMinutes / 60f)).roundToPx() + bottomSpacing.roundToPx()
            }
            val scrollLimit = (contentHeight - viewportHeight).coerceAtLeast(0)
            pendingScroll = offset.coerceIn(0f, scrollLimit.toFloat())
            scale = next
        }
        true
    }
    Column(Modifier.fillMaxSize()) {
        Row(Modifier.fillMaxWidth().heightIn(min = 54.dp), verticalAlignment = Alignment.CenterVertically) {
            Spacer(Modifier.width(labelWidth))
            for (day in days) {
                Column(Modifier.weight(1f), horizontalAlignment = Alignment.CenterHorizontally) {
                    val p = calendarDateParts(day)
                    Text(CalendarWeekdays[p.weekday - 1].take(3), style = MaterialTheme.typography.labelSmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                    CalendarDayLabel(day, today)
                }
            }
        }
        if (lanes > 0) {
            Row(Modifier.fillMaxWidth().padding(bottom = 4.dp), verticalAlignment = Alignment.Top) {
                Text("All day", modifier = Modifier.padding(top = 4.dp).width(labelWidth),
                    style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant, maxLines = 1)
                BoxWithConstraints(Modifier.weight(1f).height(19.dp * lanes).onGloballyPositioned {
                    allDayMoves.viewport = it
                    allDayMoves.content = it
                }) {
                    val width = maxWidth / dayCount
                    val target: (Offset) -> CalendarMoveTarget? = {
                        val size = allDayMoves.content?.size
                        calendarMoveTarget(it, size?.width?.toFloat() ?: 0f, days,
                            size?.height?.toFloat() ?: 0f, 1, dayCount, rtl = rtl)
                    }
                    allDayMoves.preview?.let {
                        Box(Modifier.offset(x = width * (it.day - days.first).toInt())
                            .width(width).height(19.dp * lanes)
                            .background(MaterialTheme.colorScheme.primary.copy(alpha = .22f)))
                    }
                    for (bar in bars) {
                        CalendarStrip(bar.event, calendars[bar.event.calendarId],
                            Modifier.offset(x = width * bar.first, y = 19.dp * bar.lane).width(width * bar.length)
                                .padding(horizontal = 2.dp).height(17.dp)
                                .calendarMoveDrag(bar.event, calendars[bar.event.calendarId], move, allDayMoves, zone, target = target),
                            onClick = { onOpen(bar.event) })
                    }
                }
            }
        }
        HorizontalDivider()
        Column(
            Modifier.fillMaxWidth().weight(1f)
                .onSizeChanged { viewportHeight = it.height }
                .onGloballyPositioned { timedMoves.viewport = it }
                .semantics {
                    val centre = viewportHeight / 2f
                    customActions = buildList {
                        if (scale < CalendarGridMaxScale) add(CustomAccessibilityAction("Zoom in") { zoomGrid(1.25f, centre, centre) })
                        if (scale > CalendarGridMinScale) add(CustomAccessibilityAction("Zoom out") { zoomGrid(.8f, centre, centre) })
                    }
                }
                .pointerInput(Unit) {
                    awaitEachGesture {
                        awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                        var pinching = false
                        do {
                            val event = awaitPointerEvent(PointerEventPass.Initial)
                            if (event.changes.count { it.pressed } >= 2) pinching = true
                            if (pinching) {
                                if (event.changes.count { it.pressed && it.previousPressed } >= 2) {
                                    zoomGrid(event.calculateZoom(),
                                        event.calculateCentroid(useCurrent = false).y,
                                        event.calculateCentroid(useCurrent = true).y)
                                }
                                event.changes.forEach { it.consume() }
                            }
                        } while (event.changes.any { it.pressed })
                    }
                }
                .verticalScroll(scroll),
        ) {
            Row(Modifier.fillMaxWidth().height(gridHeight).onSizeChanged { measuredGridHeight = it.height }) {
                Box(Modifier.width(labelWidth).height(gridHeight)) {
                    for (hour in 0 until 24) {
                        Text("$hour:00", style = MaterialTheme.typography.labelSmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.align(Alignment.TopCenter).offset(y = hourHeight * hour))
                    }
                }
                BoxWithConstraints(Modifier.weight(1f).height(gridHeight).onGloballyPositioned { timedMoves.content = it }) {
                    val width = maxWidth / dayCount
                    val hourPixels = with(density) { hourHeight.toPx() }
                    val target: (Offset) -> CalendarMoveTarget? = {
                        calendarMoveTarget(it, timedMoves.content?.size?.width?.toFloat() ?: 0f,
                            days, hourPixels * 24, 1, dayCount, hourPixels, rtl)
                    }
                    if (onDraft != null) {
                        val selectDraft by rememberUpdatedState(onDraft)
                        val dayWidthPixels = with(density) { width.toPx() }
                        Box(Modifier.matchParentSize().pointerInput(days, hourPixels, rtl, zone) {
                            detectTapGestures { point ->
                                calendarGridDraftAt(point, size.width.toFloat(), hourPixels, days, rtl, zone)?.let(selectDraft)
                            }
                        })
                        if (draft != null && draft.day in days) {
                            CompositionLocalProvider(LocalViewConfiguration provides eventTargets) {
                                val left = width * (draft.day - days.first).toInt()
                                val top = hourHeight * (draft.startMinute / 60f)
                                val height = hourHeight * ((draft.endMinute - draft.startMinute) / 60f)
                                val accent = MaterialTheme.colorScheme.primary
                                val shape = RoundedCornerShape(5.dp)
                                Box(
                                    Modifier.offset(x = left, y = top).width(width).height(height)
                                        .padding(horizontal = 1.dp).clip(shape)
                                        .background(accent.copy(alpha = .12f))
                                        .border(2.dp, accent, shape)
                                        .calendarGridDraftDrag(draft, days, dayWidthPixels, hourPixels, zone, rtl,
                                            resize = false, onChange = onDraft)
                                        .then(if (onExpandDraft != null)
                                            Modifier.clickable(onClickLabel = "Open event editor", onClick = onExpandDraft)
                                        else Modifier)
                                        .semantics { contentDescription = "Proposed event time" },
                                )
                                val handleWidth = minOf(width / 2, 28.dp)
                                val handleHeight = minOf(height, 18.dp)
                                Box(
                                    Modifier.offset(x = left + (width - handleWidth) / 2, y = top + height - handleHeight)
                                        .width(handleWidth).height(handleHeight)
                                        .calendarGridDraftDrag(draft, days, dayWidthPixels, hourPixels, zone, rtl,
                                            resize = true, onChange = onDraft),
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Box(Modifier.size(14.dp, 3.dp).background(accent, RoundedCornerShape(2.dp)))
                                }
                            }
                        }
                    }
                    repeat(24) { hour ->
                        HorizontalDivider(Modifier.offset(y = hourHeight * hour), color = verticalLine, thickness = 1.dp)
                    }
                    for ((index, date) in days.withIndex()) {
                        Box(Modifier.offset(x = width * index).height(hourHeight * 24).width(1.dp).background(verticalLine))
                        CompositionLocalProvider(LocalViewConfiguration provides eventTargets) {
                            for (block in timed[date].orEmpty()) {
                                val blockWidth = width / block.columns
                                val blockHeight = hourHeight * ((block.displayEnd - block.start) / 60f)
                                TimedEvent(
                                    block.event, calendars[block.event.calendarId], zone, blockWidth,
                                    showTime = blockWidth >= 64.dp && blockHeight >= titleLineHeight * 2 + 4.dp,
                                    modifier = Modifier.offset(x = width * index + blockWidth * block.column,
                                        y = hourHeight * (block.start / 60f))
                                        .width(blockWidth).height(blockHeight)
                                        .padding(horizontal = 1.dp)
                                        .calendarMoveDrag(block.event, calendars[block.event.calendarId],
                                            move, timedMoves, zone, bottomInset, target, timedGrab = true),
                                    onClick = { onOpen(block.event) },
                                )
                            }
                        }
                    }
                    timedMoves.preview?.let {
                        Box(Modifier.offset(x = width * (it.day - days.first).toInt(),
                            y = hourHeight * ((it.minute ?: 0) / 60f))
                            .width(width).height(hourHeight / 4)
                            .border(2.dp, MaterialTheme.colorScheme.primary))
                    }
                    if (todayColumn != null) {
                        val y = hourHeight * ((nowParts.hour * 60 + nowParts.minute) / 60f)
                        Box(Modifier.offset(x = width * todayColumn, y = y).width(width).height(2.dp)
                            .background(MaterialTheme.colorScheme.error))
                        Box(Modifier.offset(x = width * todayColumn, y = y - 2.dp).size(6.dp)
                            .clip(CircleShape).background(MaterialTheme.colorScheme.error))
                    }
                }
            }
            Spacer(Modifier.height(bottomSpacing))
        }
    }
}

/** Text wraps to fill the block and is cut off at its edges, never ellipsized (calendar-meetings.md "Calendar view"). */
@Composable
internal fun TimedEvent(
    event: CalendarOccurrence, calendar: WorkspaceCalendar?, zone: String,
    width: Dp, showTime: Boolean, modifier: Modifier, onClick: () -> Unit,
    onTitleLayout: (TextLayoutResult) -> Unit = {},
) {
    val accent = calendarItemColor(event.calendarId, calendar)
    val timing = "${calendarTimeLabel(event.start, zone)}–${calendarTimeLabel(event.effectiveEnd, zone)}"
    Surface(
        modifier = modifier.semantics {
            contentDescription = if (event.isDelivery) "Delivery estimate, ${event.label}, $timing" else "${event.label}, $timing"
        },
        onClick = onClick, color = accent.copy(alpha = .20f), shape = RoundedCornerShape(4.dp),
    ) {
        Column(Modifier.padding(horizontal = if (width < 60.dp) 2.dp else 5.dp, vertical = 2.dp)) {
            Text(calendarDeliveryTitle(event.label, event.isDelivery), inlineContent = calendarDeliveryIcon(),
                style = MaterialTheme.typography.labelSmall, fontWeight = FontWeight.SemiBold,
                overflow = TextOverflow.Clip, onTextLayout = onTitleLayout,
                textDecoration = if (event.cancelled) TextDecoration.LineThrough else TextDecoration.None)
            if (showTime) Text(timing, style = MaterialTheme.typography.labelSmall, overflow = TextOverflow.Clip)
        }
    }
}

@Composable
private fun calendarItemColor(id: String, calendar: WorkspaceCalendar?): Color =
    if (id == CalendarDeliverySourceId) MaterialTheme.colorScheme.tertiary else calendarColor(calendar)

private const val CalendarDeliveryIconId = "calendar-delivery"

/**
 * A delivery estimate's title with its package icon inline at the start of the first line, so the
 * icon flows with the text instead of taking a row or a column (calendar-meetings.md "Calendar view").
 */
internal fun calendarDeliveryTitle(label: String, delivery: Boolean): AnnotatedString =
    if (!delivery) AnnotatedString(label) else buildAnnotatedString {
        appendInlineContent(CalendarDeliveryIconId, "\uFFFC")
        append('\u00A0')
        append(label)
    }

/** The inline package icon for [calendarDeliveryTitle], one line of text tall at the title's size. */
@Composable
internal fun calendarDeliveryIcon(tint: Color = MaterialTheme.colorScheme.tertiary): Map<String, InlineTextContent> =
    mapOf(CalendarDeliveryIconId to InlineTextContent(Placeholder(1.em, 1.em, PlaceholderVerticalAlign.TextCenter)) {
        Icon(Glyphs.Parcel, contentDescription = null, modifier = Modifier.fillMaxSize(), tint = tint)
    })
