//go:build bench

package e2e

// The session series' edits (docs/scoreboard.md, "Session series"): per scoreboard project, in
// order, a body edit (step 3), a public-signature edit (step 4) and a second body edit (step 7).
// Each is a file relative to the project and an exact replacement: Old must occur exactly once in
// the file as the series has left it when the edit is applied (sessionApply checks it before any
// arm runs), and the same edits are applied in every arm. An empty Old appends New to the file.
//
// The body edits are behaviour-neutral rewrites inside a method the project's tests reach (an
// equivalent comparison, a local variable introduced then renamed), chosen to pass the lint the
// imported build runs (Checkstyle, PMD, SpotBugs in the Apache Commons rows; Error Prone with
// warnings as errors in gson; spring-javaformat in spring-petclinic). The signature edit adds a
// public method that delegates, with one more parameter, to a class other classes and the tests
// use: the class's public API changes, so a build that tracks APIs compiles its dependants again.
// spock-example has no main source: its edits are in the test source that holds the Publisher.

type sessionEdit struct {
	File, Old, New string
}

type sessionEdits struct {
	Body, Sig, Body2 sessionEdit
}

// javaMethod is a method with a Javadoc comment at indent ind: the summary sentence, the
// @param lines (name and text), the @return text ("" for none) and the declaration's lines (the
// first line the signature, the last the closing brace), each indented by ind plus its own.
func javaMethod(ind, summary string, params [][2]string, ret string, decl ...string) string {
	s := "\n" + ind + "/**\n" + ind + " * " + summary + "\n" + ind + " *\n"
	for _, p := range params {
		s += ind + " * @param " + p[0] + " " + p[1] + "\n"
	}
	if ret != "" {
		s += ind + " * @return " + ret + "\n"
	}
	s += ind + " */\n"
	for _, l := range decl {
		s += ind + l + "\n"
	}
	return s
}

// goBody are a Go function's body edits: a blank assignment after its opening line, then another
// (one more line, so the next edit also moves what follows).
func goBody(file, opening string) (sessionEdit, sessionEdit) {
	return sessionEdit{file, opening + "\n", opening + "\n\t_ = \"jk session series: body edit 1\"\n"},
		sessionEdit{file, "\t_ = \"jk session series: body edit 1\"\n", "\t_ = \"jk session series: body edit 2\"\n\t_ = 2\n"}
}

// goSig appends an exported method to a Go file: the package's export data changes.
func goSig(file, receiver string) sessionEdit {
	return sessionEdit{file, "", "\n// SessionSeries is the session series' public signature edit.\nfunc (" + receiver + ") SessionSeries(n int) int { return n }\n"}
}

func goEdits(file, opening, receiver string) sessionEdits {
	b, b2 := goBody(file, opening)
	return sessionEdits{Body: b, Sig: goSig(file, receiver), Body2: b2}
}

const sessionSigNote = "the session series' public signature edit."

var sessionEditsByProject = map[string]sessionEdits{
	"commons-lang": {
		Body: sessionEdit{"src/main/java/org/apache/commons/lang3/StringUtils.java",
			"    public static boolean isEmpty(final CharSequence cs) {\n        return cs == null || cs.length() == 0;\n",
			"    public static boolean isEmpty(final CharSequence cs) {\n        return cs == null || cs.length() <= 0;\n"},
		Sig: sessionEdit{"src/main/java/org/apache/commons/lang3/StringUtils.java",
			"    public StringUtils() {\n        // empty\n    }\n",
			"    public StringUtils() {\n        // empty\n    }\n" + javaMethod("    ", "Tests if a CharSequence is empty or null; "+sessionSigNote,
				[][2]string{{"cs", "the CharSequence to check, may be null."}, {"session", "ignored."}}, "{@code true} if the CharSequence is empty or null.",
				"public static boolean isEmptySession(final CharSequence cs, final int session) {", "    return isEmpty(cs);", "}")},
		Body2: sessionEdit{"src/main/java/org/apache/commons/lang3/StringUtils.java",
			"        return cs == null || cs.length() <= 0;\n", "        return cs == null || cs.length() < 1;\n"},
	},
	"commons-text": {
		Body: sessionEdit{"src/main/java/org/apache/commons/text/TextStringBuilder.java",
			"    public boolean isEmpty() {\n        return size == 0;\n", "    public boolean isEmpty() {\n        return size <= 0;\n"},
		Sig: sessionEdit{"src/main/java/org/apache/commons/text/TextStringBuilder.java",
			"            throw new StringIndexOutOfBoundsException(\"end < start\");\n        }\n        return endIndex;\n    }\n",
			"            throw new StringIndexOutOfBoundsException(\"end < start\");\n        }\n        return endIndex;\n    }\n" +
				javaMethod("    ", "Tests if the string builder is empty; "+sessionSigNote,
					[][2]string{{"session", "ignored."}}, "{@code true} if the size is {@code 0}.",
					"public boolean isEmptySession(final int session) {", "    return isEmpty();", "}")},
		Body2: sessionEdit{"src/main/java/org/apache/commons/text/TextStringBuilder.java",
			"    public boolean isEmpty() {\n        return size <= 0;\n", "    public boolean isEmpty() {\n        return size < 1;\n"},
	},
	"commons-io": {
		Body: sessionEdit{"src/main/java/org/apache/commons/io/IOUtils.java",
			"        final long count = copyLarge(inputStream, outputStream);\n        return count > Integer.MAX_VALUE ? EOF : (int) count;\n",
			"        final long count = copyLarge(inputStream, outputStream);\n        return count >= Integer.MAX_VALUE + 1L ? EOF : (int) count;\n"},
		Sig: sessionEdit{"src/main/java/org/apache/commons/io/IOUtils.java",
			"    public IOUtils() { // NOSONAR\n        // empty\n    }\n",
			"    public IOUtils() { // NOSONAR\n        // empty\n    }\n" + javaMethod("    ", "Copies bytes from an InputStream to an OutputStream; "+sessionSigNote,
				[][2]string{{"inputStream", "the InputStream to read."}, {"outputStream", "the OutputStream to write."}, {"session", "ignored."}},
				"the number of bytes copied, or -1 if greater than {@link Integer#MAX_VALUE}.",
				"public static int copySession(final InputStream inputStream, final OutputStream outputStream, final int session) throws IOException {",
				"    return copy(inputStream, outputStream);", "}")},
		Body2: sessionEdit{"src/main/java/org/apache/commons/io/IOUtils.java",
			"        return count >= Integer.MAX_VALUE + 1L ? EOF : (int) count;\n", "        return count <= Integer.MAX_VALUE ? (int) count : EOF;\n"},
	},
	"commons-collections": {
		Body: sessionEdit{"src/main/java/org/apache/commons/collections4/CollectionUtils.java",
			"    static void checkIndexBounds(final int index) {\n        if (index < 0) {\n",
			"    static void checkIndexBounds(final int index) {\n        if (index <= -1) {\n"},
		Sig: sessionEdit{"src/main/java/org/apache/commons/collections4/CollectionUtils.java",
			"    private CollectionUtils() {\n        // empty\n    }\n",
			"    private CollectionUtils() {\n        // empty\n    }\n" + javaMethod("    ", "Null-safe check if the specified collection is empty; "+sessionSigNote,
				[][2]string{{"coll", "the collection to check, may be null."}, {"session", "ignored."}}, "true if empty or null.",
				"public static boolean isEmptySession(final Collection<?> coll, final int session) {", "    return isEmpty(coll);", "}")},
		Body2: sessionEdit{"src/main/java/org/apache/commons/collections4/CollectionUtils.java",
			"    static void checkIndexBounds(final int index) {\n        if (index <= -1) {\n",
			"    static void checkIndexBounds(final int index) {\n        if (0 > index) {\n"},
	},
	"gson": {
		Body: sessionEdit{"gson/src/main/java/com/google/gson/Gson.java",
			"      return toJson(JsonNull.INSTANCE);\n    }\n    return toJson(src, src.getClass());\n",
			"      return toJson(JsonNull.INSTANCE);\n    }\n    Class<?> type = src.getClass();\n    return toJson(src, type);\n"},
		Sig: sessionEdit{"gson/src/main/java/com/google/gson/Gson.java",
			"        + constructorConstructor\n        + \"}\";\n  }\n",
			"        + constructorConstructor\n        + \"}\";\n  }\n" + javaMethod("  ", "Serializes the specified object into its JSON representation; "+sessionSigNote,
				[][2]string{{"src", "the object for which JSON representation is to be created"}, {"session", "ignored"}}, "JSON representation of {@code src}.",
				"public String toJsonSession(Object src, int session) {", "  return toJson(src);", "}")},
		Body2: sessionEdit{"gson/src/main/java/com/google/gson/Gson.java",
			"    Class<?> type = src.getClass();\n    return toJson(src, type);\n", "    Class<?> srcType = src.getClass();\n    return toJson(src, srcType);\n"},
	},
	"jackson-core": {
		Body: sessionEdit{"src/main/java/com/fasterxml/jackson/core/JsonFactory.java",
			"        final int strLen = content.length();\n        // Actually, let's use this for medium-sized content, up to 64kB chunk (32kb char)\n        if ((_inputDecorator != null) || (strLen > 0x8000) || !canUseCharArrays()) {\n",
			"        final int strLen = content.length();\n        // Actually, let's use this for medium-sized content, up to 64kB chunk (32kb char)\n        if ((_inputDecorator != null) || (strLen >= 0x8001) || !canUseCharArrays()) {\n"},
		Sig: sessionEdit{"src/main/java/com/fasterxml/jackson/core/JsonFactory.java",
			"        return getFormatName() == FORMAT_NAME_JSON;\n    }\n",
			"        return getFormatName() == FORMAT_NAME_JSON;\n    }\n" + javaMethod("    ", "Constructs a parser for the given String; "+sessionSigNote,
				[][2]string{{"content", "the JSON content to parse"}, {"session", "ignored"}}, "the parser constructed",
				"public JsonParser createParserSession(String content, int session) throws IOException {", "    return createParser(content);", "}")},
		Body2: sessionEdit{"src/main/java/com/fasterxml/jackson/core/JsonFactory.java",
			"(_inputDecorator != null) || (strLen >= 0x8001) || !canUseCharArrays()", "(_inputDecorator != null) || (0x8000 < strLen) || !canUseCharArrays()"},
	},
	"assertj": {
		// Not Assertions: assertj's tests hold its entry points' methods equal to WithAssertions'
		// and the soft assertions'; the internal Strings has many dependants and no such test.
		Body: sessionEdit{"assertj-core/src/main/java/org/assertj/core/internal/Strings.java",
			"    if (actual.length() == 0) throw failures.failure(info, shouldContainOnlyDigits(actual));\n",
			"    if (actual.length() <= 0) throw failures.failure(info, shouldContainOnlyDigits(actual));\n"},
		Sig: sessionEdit{"assertj-core/src/main/java/org/assertj/core/internal/Strings.java",
			"public class Strings {\n",
			"public class Strings {\n" + javaMethod("  ", "Asserts that the given CharSequence contains only digits; "+sessionSigNote,
				[][2]string{{"info", "contains information about the assertion."}, {"actual", "the given CharSequence."}, {"session", "ignored."}}, "",
				"public void assertContainsOnlyDigitsSession(AssertionInfo info, CharSequence actual, int session) {", "  assertContainsOnlyDigits(info, actual);", "}")},
		Body2: sessionEdit{"assertj-core/src/main/java/org/assertj/core/internal/Strings.java",
			"    if (actual.length() <= 0) throw failures.failure(info, shouldContainOnlyDigits(actual));\n",
			"    if (actual.length() < 1) throw failures.failure(info, shouldContainOnlyDigits(actual));\n"},
	},
	"guava": {
		Body: sessionEdit{"guava/src/com/google/common/base/Strings.java",
			"  public static boolean isNullOrEmpty(@Nullable String string) {\n    return Platform.stringIsNullOrEmpty(string);\n",
			"  public static boolean isNullOrEmpty(@Nullable String string) {\n    boolean result = Platform.stringIsNullOrEmpty(string);\n    return result;\n"},
		// The String parameter is @Nullable: StringsTest's NullPointerTester passes null to every
		// public static method's parameters that are not.
		Sig: sessionEdit{"guava/src/com/google/common/base/Strings.java",
			"      return \"<\" + objectToString + \" threw \" + e.getClass().getName() + \">\";\n    }\n  }\n",
			"      return \"<\" + objectToString + \" threw \" + e.getClass().getName() + \">\";\n    }\n  }\n" +
				javaMethod("  ", "Returns {@code true} if the given string is null or is the empty string; "+sessionSigNote,
					[][2]string{{"string", "a string reference to check"}, {"session", "ignored"}}, "{@code true} if the string is null or is the empty string",
					"public static boolean isNullOrEmptySession(@Nullable String string, int session) {", "  return isNullOrEmpty(string);", "}")},
		Body2: sessionEdit{"guava/src/com/google/common/base/Strings.java",
			"    boolean result = Platform.stringIsNullOrEmpty(string);\n    return result;\n", "    boolean empty = Platform.stringIsNullOrEmpty(string);\n    return empty;\n"},
	},
	"spring-petclinic": {
		Body: sessionEdit{"src/main/java/org/springframework/samples/petclinic/owner/Owner.java",
			"\tpublic Pet getPet(String name) {\n\t\treturn getPet(name, false);\n",
			"\tpublic Pet getPet(String name) {\n\t\tboolean ignoreNew = false;\n\t\treturn getPet(name, ignoreNew);\n"},
		Sig: sessionEdit{"src/main/java/org/springframework/samples/petclinic/owner/Owner.java",
			"\t\tpet.addVisit(visit);\n\t}\n",
			"\t\tpet.addVisit(visit);\n\t}\n\n\tpublic Pet getPetSession(String name, int session) {\n\t\treturn getPet(name);\n\t}\n"},
		Body2: sessionEdit{"src/main/java/org/springframework/samples/petclinic/owner/Owner.java",
			"\t\tboolean ignoreNew = false;\n\t\treturn getPet(name, ignoreNew);\n", "\t\tboolean skipNew = false;\n\t\treturn getPet(name, skipNew);\n"},
	},
	"quarkus-getting-started": {
		Body: sessionEdit{"src/main/java/org/acme/getting/started/GreetingService.java",
			"        return \"hello \" + name;\n", "        String greeting = \"hello \" + name;\n        return greeting;\n"},
		Sig: sessionEdit{"src/main/java/org/acme/getting/started/GreetingService.java",
			"public class GreetingService {\n",
			"public class GreetingService {\n\n    public String greetingSession(String name, int session) {\n        return greeting(name);\n    }\n"},
		Body2: sessionEdit{"src/main/java/org/acme/getting/started/GreetingService.java",
			"        String greeting = \"hello \" + name;\n        return greeting;\n", "        String message = \"hello \" + name;\n        return message;\n"},
	},
	"mockito": {
		Body: sessionEdit{"mockito-core/src/main/java/org/mockito/Mockito.java",
			"    public static <T> T mock(Class<T> classToMock) {\n        return mock(classToMock, withSettings());\n",
			"    public static <T> T mock(Class<T> classToMock) {\n        MockSettings settings = withSettings();\n        return mock(classToMock, settings);\n"},
		Sig: sessionEdit{"mockito-core/src/main/java/org/mockito/Mockito.java",
			"    public static LenientStubber lenient() {\n        return MOCKITO_CORE.lenient();\n    }\n",
			"    public static LenientStubber lenient() {\n        return MOCKITO_CORE.lenient();\n    }\n" + javaMethod("    ", "Creates a mock object of the given class; "+sessionSigNote,
				[][2]string{{"classToMock", "class or interface to mock"}, {"session", "ignored"}, {"<T>", "the type of the mock"}}, "mock object",
				"public static <T> T mockSession(Class<T> classToMock, int session) {", "    return mock(classToMock);", "}")},
		Body2: sessionEdit{"mockito-core/src/main/java/org/mockito/Mockito.java",
			"        MockSettings settings = withSettings();\n        return mock(classToMock, settings);\n",
			"        MockSettings mockSettings = withSettings();\n        return mock(classToMock, mockSettings);\n"},
	},
	"hoplite": {
		Body: sessionEdit{"hoplite-core/src/main/kotlin/com/sksamuel/hoplite/ConfigLoaderBuilder.kt",
			"  fun addPropertySources(propertySources: Iterable<PropertySource>): ConfigLoaderBuilder = apply {\n    this.propertySources.addAll(propertySources)\n",
			"  fun addPropertySources(propertySources: Iterable<PropertySource>): ConfigLoaderBuilder = apply {\n    val sources = propertySources.toList()\n    this.propertySources.addAll(sources)\n"},
		Sig: sessionEdit{"hoplite-core/src/main/kotlin/com/sksamuel/hoplite/ConfigLoaderBuilder.kt",
			"  fun addSource(propertySource: PropertySource) = addPropertySource(propertySource)\n",
			"  fun addSource(propertySource: PropertySource) = addPropertySource(propertySource)\n  fun addSourceSession(propertySource: PropertySource, session: Int) = addPropertySource(propertySource)\n"},
		Body2: sessionEdit{"hoplite-core/src/main/kotlin/com/sksamuel/hoplite/ConfigLoaderBuilder.kt",
			"    val sources = propertySources.toList()\n    this.propertySources.addAll(sources)\n", "    val added = propertySources.toList()\n    this.propertySources.addAll(added)\n"},
	},
	"spock-example": {
		Body:  sessionEdit{"src/test/groovy/PublisherSubscriberSpec.groovy", "  def send(event) {\n", "  def send(event) {\n    assert subscribers != null\n"},
		Sig:   sessionEdit{"src/test/groovy/PublisherSubscriberSpec.groovy", "  def subscribers = []\n", "  def subscribers = []\n\n  def sendSession(event, int session) {\n    send(event)\n  }\n"},
		Body2: sessionEdit{"src/test/groovy/PublisherSubscriberSpec.groovy", "    assert subscribers != null\n", "    assert subscribers.size() >= 0\n"},
	},
	"cobra":      goEdits("command.go", "func (c *Command) Execute() error {", "c *Command"),
	"go-sqlite3": goEdits("sqlite3.go", "func (c *SQLiteConn) Exec(query string, args []driver.Value) (driver.Result, error) {", "c *SQLiteConn"),
	"sentry-go":  goEdits("client.go", "func (client *Client) CaptureException(exception error, hint *EventHint, scope EventModifier) *EventID {", "client *Client"),
	"caddy":      goEdits("context.go", "func (ctx Context) LoadModule(structPointer any, fieldName string) (any, error) {", "ctx Context"),
	"helm": goEdits("pkg/action/action.go",
		"func (cfg *Configuration) Init(getter genericclioptions.RESTClientGetter, namespace, helmDriver string, log DebugLog) error {", "cfg *Configuration"),
}
