package io.most.shared

// Google Photos on the Accounts page and Setup (google-photos.md "On the Accounts
// page", "Setup").

/** The account's ID and network. */
const val GPhotosAccountId = "gphotos:takeout"
const val GPhotosNetwork = "gphotos"

/** Takeout's start page for a new export. */
const val TakeoutStartUrl = "https://takeout.google.com/?pli=1"

/**
 * The steps on Google's page, in order, as Setup lists them to do by hand. A .zip part
 * resumes after a restart; 50 GB keeps the export to few parts (google-photos.md "Setup").
 */
val TakeoutSetupSteps = listOf(
    "Tap Deselect all.",
    "Select only Google Photos, with All photo albums included.",
    "Tap Next step.",
    "Destination: Send download link via email.",
    "Frequency: Export every month for 1 year (or every 2 months, if that is the only choice).",
    "After the first export: choose Only new and updated items.",
    "File type: .zip. Size: 50 GB.",
    "Tap Create export.",
)

/** The setup panel's first line: what is read, and which account to pick. */
const val TakeoutSetupIntro = "mux reads only your photos' details (names, places, dates), never the photo files. " +
    "Pick the account that holds your photos, then on Google's page:"

suspend fun Api.gphotosAdd() { client.call("gphotos.add") }

/**
 * Set up export, and Google Photos under Add a network: adds the account and opens the Takeout
 * browser on Takeout's start page at once, where Setup fills in the export.
 */
suspend fun gphotosStartSetup(api: Api) {
    api.gphotosAdd()
    GPhotosHook.openSetup?.invoke()
}
