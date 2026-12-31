package scheduler

// 本文件集中计划发生、派发意图与停用竞态的裁决坐标。
// 计划保存不建根任务，发生与派发意图同事务保存并按原发生键幂等受理。
// 取得单次派发资格与停用须在计划库串行，停用不自动取消已受理任务。
// 夏令时、多副本同发生或受理回执丢失只按原发生键查证，不换键重发旧代次。
// 裁决只表达坐标，不写任务运行库、不开放外部事件入口、不作放行证据。

// OccurrenceStep 是发生与停用竞态的唯一裁决，不建任务或写其他领域仓储。
type OccurrenceStep string

const (
	// OccurrenceQualify 表示资格可取得，同一发生键最多受理一次。
	OccurrenceQualify OccurrenceStep = "QUALIFY"
	// OccurrenceInFlight 表示资格先于停用，只归入原在途交接。
	OccurrenceInFlight OccurrenceStep = "IN_FLIGHT"
	// OccurrenceHold 表示停用先提交或事实未齐，保持未决、不取得新资格。
	OccurrenceHold OccurrenceStep = "HOLD"
	// OccurrenceLookup 表示回执未知或重复触发，按原发生键查证。
	OccurrenceLookup OccurrenceStep = "LOOKUP"
	// OccurrenceSeal 表示换键重发或停用自动取消已受理任务，立即封闭。
	OccurrenceSeal OccurrenceStep = "SEAL"
)

// OccurrenceFacts 是发生裁决须分别确认的权威事实，不含凭据或提交正文。
type OccurrenceFacts struct {
	PlanSaved             bool // 计划修订已提交，且未建根任务。
	IntentInSameTx        bool // 发生与派发意图在同一计划库事务保存。
	Serialized            bool // 资格取得与停用已在计划库串行。
	OriginalOccurrenceKey bool // 按原发生键与持久命令键查证。
	StopCommitted         bool // 停用已提交。
	QualificationFirst    bool // 资格提交先于停用提交。
	QualificationTaken    bool // 单次派发资格已取得。
	ReceiptUnknown        bool // 受理回执未知或丢失。
	DuplicateTrigger      bool // 夏令时或多副本造成同发生重复触发。
	CommandKeyChanged     bool // 是否换键重发旧代次请求。
	AutoCancelAccepted    bool // 是否由停用自动取消已受理任务。
}

// occurrenceAdmission 按「原键与事务 → 未知查证 → 双顺序竞态」给出唯一裁决。
func occurrenceAdmission(f OccurrenceFacts) OccurrenceStep {
	// 换键重发、停用自动取消已受理任务或不按原键查证一律封闭。
	if f.CommandKeyChanged || f.AutoCancelAccepted || !f.OriginalOccurrenceKey {
		return OccurrenceSeal
	}
	// 计划未保存、意图未同事务或竞态未串行保持未决，不新建根任务。
	if !f.PlanSaved || !f.IntentInSameTx || !f.Serialized {
		return OccurrenceHold
	}
	// 回执未知或同发生重复触发按原键查证，最多受理一次。
	if f.ReceiptUnknown || f.DuplicateTrigger {
		return OccurrenceLookup
	}
	// 资格已取得而回执丢失不换键重发，只沿原持久命令键查证。
	// 停用先提交则旧发生不得取得资格；两顺序结果不互相覆盖。
	if f.StopCommitted && !f.QualificationFirst {
		return OccurrenceHold
	}
	if f.QualificationFirst && f.StopCommitted {
		return OccurrenceInFlight
	}
	if f.QualificationTaken {
		return OccurrenceHold
	}
	return OccurrenceQualify
}
