package io.most.shared

/** A current writable entry of the linked Android contact. The platform validates its opaque ID again on save. */
data class PhoneContactTarget(val lookupKey: String, val id: String, val label: String)
