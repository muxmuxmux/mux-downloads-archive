package io.most.shared

actual suspend fun findFace(path: String): FaceBox? = null

actual suspend fun findFaces(path: String): List<FaceBox> = emptyList()
