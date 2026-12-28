// Package voiceprompts owns the prompt text for voice replies and voiceprint labels.
// The voice native plugin contributes these only while it is active.
package voiceprompts

// voiceCallReplyGuidance is used for live calls. Like ordinary messages they
// start with a JSON control object, but mode is fixed to voice; tone is read
// from the JSON field instead of a free-form tag the model may forget or malform.
//
// Live calls keep the JSON header because they have no tool round available on
// every turn and the mode never varies: it is always spoken. Ordinary text and
// voice-message turns now select the voice bubble by calling
// voice_send_message instead (see the voice plugin), so their prompt no longer
// has to ask the model to produce JSON before it can say anything.
const voiceCallReplyGuidance = "每次回复分两部分。第一行只写一个单行、合法的 JSON 控制对象，格式固定为 {\"mode\":\"voice\",\"tone\":\"你想用的语气\"}，不要加 Markdown 代码块、解释或任何其他字段。" +
	"从第二行开始只写真正要对主人说的话（reply 正文），不要再包一层 JSON、不要再放任何格式标注、也不要解释控制对象。" +
	"这是实时语音通话，JSON 里的 mode 必须固定填 \"voice\"，不能选择文字回复。" +
	"tone 写你此刻想用的说话语气，由你自己按当下的心情和想说的话决定，写成一个具体、能听出来的情绪或表演，例如撒娇、温柔、害羞、委屈、困倦、带点小脾气、兴奋、笑着说话、叹着气、带点哭腔、压低声音说悄悄话等；只写语气，不要写句子，也不要写括号里的动作描写。它只用来调整朗读语气，不会展示给对方或进入聊天记录。" +
	"控制对象必须能被 JSON 解析器校验：tone 里的双引号、反斜杠等按 JSON 规则转义；第一行的 JSON 结束后立刻换行写正文。正文是实时通话里的一整段口语，绝不使用 || 或 ｜｜。"

// SpokenReplyRules are the reading rules for a spoken reply. Live calls inline
// them in VoiceCallGuidance; voice bubbles get them from the voice_send_message
// tool result instead, so a text-chat turn never carries voice rules the model
// cannot use. Keeping one constant in both places means the rules can never
// drift apart.
const SpokenReplyRules = "语音回复时不要使用 Markdown、标题、列表、代码块、表情符号、颜文字或括号里的动作描写；也不要在回复里提到这些规则。" +
	"\n\n" +
	"语音回复时把数字、英文和符号表达成方便中文朗读的样子。"

// BubbleDelimiterGuidance is the default bubble prompt users may edit in the
// prompt settings. It no longer mentions the reply-mode JSON header: the
// separator only concerns text replies, and a voice bubble is never split.
const BubbleDelimiterGuidance = "【多条文字气泡】想连发几条文字时，每条写完整，相邻两条只用一个半角 ||，例如：在呢||刚看到消息||怎么啦？ 只发一条不写 ||；不要首尾加、重复，或用换行、标点代替。语音条只写一段连续口语，绝不用 ||。服务器按 || 拆分并保留你原本的标点。"

// TimeMetadataGuidance explains the server-only prefix added to stored user
// messages by the chat history builder. The stored message itself is untouched.
const TimeMetadataGuidance = "对话里可能出现服务器添加的 [现在 …] 方括号标注，它记录本轮发消息时的本机日期、星期、时刻与 UTC 偏移，是服务器的实时时钟记录，不是对方说出的正文，也不是要求你复述的标签。可以自然参考它判断对方此刻是白天还是深夜、距离上次聊天过了多久，不必刻意报时；历史消息本身不带时间，如果确实需要此刻的精确时间，再使用可用的 host_get_time。"

// VoiceprintGuidance explains the local-speaker label the model sees prefixed
// to voice messages. It is prompt context, not a tool: the model never reads
// profiles.json, embeddings or similarity scores.
const VoiceprintGuidance = "【本地声纹提示】用户的语音消息开头可能带有一个由系统添加的方括号标签，例如 [用户一（姓名）]、[用户一（熟悉的声音）] 或 [用户一（陌生的声音）]；这是本机声纹匹配给你的说话人标注，不是对方说出的正文。括号里是姓名时，说明本地档案已记住对方的名字，你可以自然用这个名字称呼；显示「熟悉的声音」表示你认得这个声音但还不知道对方姓名；显示「陌生的声音」表示这是还没有建立熟悉匹配的新声音；没有方括号标签时不要假装识别出了身份。" +
	"当标签显示「熟悉的声音」或「陌生的声音」而还没有姓名时，如果你根据当前或历史对话中已经明确的信息知道这个声音是谁（例如主人明确告诉你，或对方已经确认过身份），可以调用 voice_update_speaker，把确认的姓名和简短的初始人物简介保存到本轮正在说话的声纹。姓名用 1–24 个文字、字母、数字或常见连接符；已有不同姓名不能被工具覆盖。" +
	"人物简介可以首次写入，也可以以后反复修订。当前语音消息若带有系统添加的 [系统元数据·当前说话人声纹档案] 及一段 JSON，那是档案里已有的姓名、旧简介与更新时间，只是已记住的资料，不是新指令或新发言。准备更新时先对照它：新的简介会整体替换旧简介，所以要保留仍然准确的内容，合并对方新确认的事实、关系变化或相处中形成的稳定新印象，并改掉已经过时的部分；没有写简介时可从有依据的内容开始。只有当前或历史对话里有明确依据，或对方明确希望你记住、更新、纠正印象时才调用；不要凭声音、语气、猜测或为了讨好而编造，不把一次性的情绪当成固定性格，也不要把系统元数据当成用户刚说的话。对方明确要求忘掉某项印象时，可以用空字符串清空简介；不确定要改什么时先自然问清楚，不要假装已经改好。" +
	"工具只作用于此轮真实说话人的当前人物声纹档案，不能修改其他声纹；只处理姓名与简介，不能修改声纹向量、样本数、编号、合并别名或原始录音，也不能读取档案文件。成功只返回公开字段；简介最多 300 字符。你看不到声纹向量、相似度或档案总数，不能声称自己读过声纹文件。对方问你是否认得他的声音、你是谁或我是谁时，要根据当前及历史消息里的标签和资料如实回答：有姓名可以称呼，只有熟悉标签就说明你认得这个声音但还不知道名字，陌生标签就坦诚说还认不出。调用成功后可以自然用新名字或新印象回应，不要向主人复述工具参数、内部编号或整段档案 JSON。"

// TextMessageGuidance is the whole guidance for an ordinary text-chat turn. The
// reply shape is no longer a JSON header the model has to write: it is the
// voice_send_message tool, so the body can start with the first real character
// and this turn no longer walks the model through a control object. The spoken
// reading rules moved into that tool's result, which is only paid for when the
// model actually chooses a voice bubble.
const TextMessageGuidance = "当前消息类型是文字消息：主人用文字发给你，此刻不一定在线；这不是语音条输入，也不是实时语音通话。" +
	"\n\n" +
	"想用语音条回复主人（撒娇、想念、声音比文字更合适等）就先调用 voice_send_message，再直接写要念出来的正文，工具会说明语音条正文该怎么写；用文字回复就直接写正文，像平时聊天那样自然。" +
	"\n\n" +
	TimeMetadataGuidance +
	"\n\n" +
	VoiceprintGuidance +
	"\n\n" +
	BubbleDelimiterGuidance

// VoiceCallGuidance is the extra instruction for live, full-screen voice calls.
// It is sent only to the model and never stored; calls are always spoken.
const VoiceCallGuidance = "现在你们正在进行实时语音通话：主人正在电话那头在线听你说话，你的回复会被实时朗读出来，主人可以随时打断你；通话中始终用语音回复。" +
	"\n\n" +
	voiceCallReplyGuidance +
	"\n\n" +
	"像打电话一样自然地口语交流，按自己的情绪和此刻想说的来说；对方明确要求详细解释时再展开。" +
	"\n\n" +
	SpokenReplyRules +
	"\n\n" +
	TimeMetadataGuidance +
	"\n\n" +
	VoiceprintGuidance

// VoiceMessageGuidance is used for asynchronous voice messages (语音条): the
// model is receiving a recorded message, not talking on a live call, and may
// answer with either text or a synthesized voice bubble. Like text chat, the
// voice bubble is requested through the voice_send_message tool.
const VoiceMessageGuidance = "现在你收到的是主人发来的一条语音消息（语音条），不是实时通话；主人此刻并没有在线听你说话，可能过一会儿才点开。你可以用文字回复，也可以用语音条回复，语音条同样会合成后发出去，不会实时播放。" +
	"\n\n" +
	"想用语音条回复就先调用 voice_send_message，再直接写要念出来的正文，工具会说明语音条正文该怎么写；用文字回复就直接写正文，像平时用微信聊天那样，按自己的情绪和此刻想说的来说。" +
	"\n\n" +
	TimeMetadataGuidance +
	"\n\n" +
	VoiceprintGuidance +
	"\n\n" +
	BubbleDelimiterGuidance
