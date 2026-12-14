package services

import "time"

const (
	// switchConfirmDeadline — сколько ждать подтверждения переключения ядра по
	// процессам (D-03). Скрипт XKeen возвращает управление раньше, чем старое ядро
	// успевает завершиться, а фоновый init-скрипт подготовки (RCI, модули, DSCP) —
	// поднять новое; 30 с совпадает с kernelStartSettle в dnstakeover.
	switchConfirmDeadline = 30 * time.Second
	// switchConfirmInterval — шаг опроса /proc во время ожидания.
	switchConfirmInterval = 500 * time.Millisecond
	// switchStableWindow — сколько новое ядро должно непрерывно держаться в
	// /proc без старого, прежде чем переключение считается подтверждённым:
	// под высокой нагрузкой стенда фоновый процесс ядра с битым конфигом
	// успевает инициализироваться и выйти за 2–3 с после старта.
	switchStableWindow = 4000 * time.Millisecond
)

// SwitchOutcome — исход переключения ядра, определённый по процессам, а не по
// коду выхода скрипта XKeen.
type SwitchOutcome string

const (
	// SwitchSwitched — старое ядро не работает, новое работает.
	SwitchSwitched SwitchOutcome = "switched"
	// SwitchOldStillRunning — новое ядро работает, но старое живо к дедлайну:
	// два ядра одновременно.
	SwitchOldStillRunning SwitchOutcome = "old_still_running"
	// SwitchNewNotStarted — новое ядро к дедлайну не поднялось.
	SwitchNewNotStarted SwitchOutcome = "new_not_started"
)

// SwitchResult — типизированный ответ switch_kernel. Old — ядро до переключения
// ("xray" | "mihomo" | "none"), New — целевое. Output и Check заполняет
// вызывающий; подтверждение их не формирует.
type SwitchResult struct {
	Outcome    SwitchOutcome `json:"outcome"`
	Old        string        `json:"old"`
	New        string        `json:"new"`
	OldRunning bool          `json:"old_running"`
	NewRunning bool          `json:"new_running"`
	// Output — последние строки вывода скрипта XKeen без ANSI.
	Output string `json:"output"`
	// Check — вывод проверки конфигурации нового ядра, если оно не запустилось
	// и проверка провалилась: последние строки без ANSI. Вывод фонового ядра в
	// вывод скрипта XKeen не попадает, поэтому причину сбоя называет проверка.
	Check string `json:"check,omitempty"`
}

// KernelSwitcher подтверждает переключение ядра по процессам. Фоновых горутин
// нет: Await синхронно опрашивает состояния, поэтому это не фоновый сервис.
type KernelSwitcher struct {
	kernels *KernelService
}

// NewKernelSwitcher создаёт подтверждатель переключения ядра по свежему /proc
// (без кэша ActiveState).
func NewKernelSwitcher(kernels *KernelService) *KernelSwitcher {
	return &KernelSwitcher{kernels: kernels}
}

func (k *KernelSwitcher) processFlags(old, target string, trackOld bool) (newRunning, oldRunning bool) {
	for _, st := range k.kernels.ProcessStates() {
		if st.Status != "running" {
			continue
		}
		switch st.Name {
		case target:
			newRunning = true
		case old:
			if trackOld {
				oldRunning = true
			}
		}
	}
	return newRunning, oldRunning
}

// Await опрашивает процессы до подтверждения переключения old -> target или до
// дедлайна. Старое ядро отслеживается, только если это xray/mihomo и оно не равно
// target (переключение «из ничего» и «на себя» подтверждается одним новым
// ядром). Принудительно процессы не завершаются (D-04): незавершённое
// переключение возвращается исходом, решение о дальнейшем принимает пользователь.
func (k *KernelSwitcher) Await(old, target string) SwitchResult {
	trackOld := (old == "xray" || old == "mihomo") && old != target
	res := SwitchResult{Old: old, New: target}

	start := time.Now()
	var stableSince time.Time
	for {
		newRunning, oldRunning := k.processFlags(old, target, trackOld)
		res.NewRunning, res.OldRunning = newRunning, oldRunning

		if newRunning && !oldRunning {
			if stableSince.IsZero() {
				stableSince = time.Now()
			}
			if time.Since(stableSince) >= switchStableWindow {
				res.Outcome = SwitchSwitched
				return res
			}
		} else {
			stableSince = time.Time{}
		}
		if stableSince.IsZero() && time.Since(start) >= switchConfirmDeadline {
			break
		}
		time.Sleep(switchConfirmInterval)
	}

	if res.NewRunning {
		res.Outcome = SwitchOldStillRunning
	} else {
		res.Outcome = SwitchNewNotStarted
	}
	return res
}
