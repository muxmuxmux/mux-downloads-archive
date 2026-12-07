package io.most.shared

import kotlin.test.Test
import kotlin.test.assertEquals

class MuxSpeechTextTest {
    private val lexicon = setOf(
        "hi", "alice", "i'm", "running", "late", "see", "you", "at", "three", "forty", "five", "o'clock",
        "pm", "it", "is", "twenty", "one", "point", "percent", "the", "meeting", "with", "and", "bob",
        "two", "thousand", "hundred", "fifteen", "oh", "minus", "seven", "nine",
    )
    private val known: (String) -> Boolean = { it in lexicon }

    @Test
    fun numbersBecomeWords() {
        assertEquals("zero", numberWords(0))
        assertEquals("forty five", numberWords(45))
        assertEquals("two thousand four hundred fifteen", numberWords(2415))
        assertEquals("one million", numberWords(1_000_000))
        assertEquals("minus seven", numberWords(-7))
    }

    @Test
    fun timesDecimalsAndSymbolsAreSpelled() {
        assertEquals("See you at three forty five PM", spellForLexicon("See you at 3:45 PM"))
        assertEquals("five o'clock", spellForLexicon("5:00"))
        assertEquals("nine oh five", spellForLexicon("9:05"))
        assertEquals("twenty one point five percent", spellForLexicon("21.5%"))
        assertEquals("two thousand four hundred fifteen", spellForLexicon("2,415"))
        assertEquals("Alice  and  Bob", spellForLexicon("Alice & Bob"))
    }

    @Test
    fun longDigitStringsAreReadDigitByDigit() {
        assertEquals("one six one three five five five zero one two three four five", spellForLexicon("1613555012345"))
    }

    @Test
    fun sentencesSplitAtTheirEnds() {
        assertEquals(listOf("Hi Alice.", "I'm late!", "See you?", "No end"), speechSentences("Hi Alice. I'm late! See you? No end"))
        assertEquals(listOf("It is 3.5 percent."), speechSentences("It is 3.5 percent."), "a decimal point is not a sentence end")
        assertEquals(listOf("Line one", "line two"), speechSentences("Line one\nline two"))
        assertEquals(emptyList(), speechSentences("  "))
    }

    @Test
    fun unknownWordsAreFoundLowerCasedWithPossessives() {
        assertEquals(emptyList(), unknownWords("Hi Alice, I'm running late.", known))
        assertEquals(listOf("zorbleflax"), unknownWords("The Zorbleflax arrived", { it in setOf("the", "arrived") }))
        assertEquals(emptyList(), unknownWords("Alice's meeting", known), "a possessive of a known word is known")
        assertEquals(emptyList(), unknownWords("3 4 , . !", known), "no words, nothing unknown")
    }

    @Test
    fun aSentenceWithAnUnknownWordGoesToTheSystemVoice() {
        val plan = planMuxSpeech("Hi Alice. The zorbleflax arrived. See you at 3:45 PM!", known)
        assertEquals(
            listOf(
                MuxSpeechPart("Hi Alice.", mux = true),
                MuxSpeechPart("The zorbleflax arrived.", mux = false),
                MuxSpeechPart("See you at three forty five PM!", mux = true),
            ),
            plan,
        )
    }

    @Test
    fun neighbouringSentencesWithTheSameReaderAreJoined() {
        assertEquals(listOf(MuxSpeechPart("Hi Alice. I'm running late.", mux = true)), planMuxSpeech("Hi Alice. I'm running late.", known))
        assertEquals(listOf(MuxSpeechPart("Zorb one. Zorb two.", mux = false)), planMuxSpeech("Zorb one. Zorb two.", known))
        assertEquals(emptyList(), planMuxSpeech("", known))
    }
}
