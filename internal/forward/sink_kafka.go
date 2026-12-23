package forward

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/loglens/loglens/internal/store"
)

// Kafka 转发。
//
// 用 Writer 而不是自己维护 batch：kafka-go 的 Writer 内部已经做了
// topic 元数据缓存、分区选择与失败重试，日志场景不需要自定义分区策略。
// Writer 按「目标 ID + topic」缓存，配置改了自动重建。

type kwKey struct {
	id    int64
	topic string
}

var (
	kwMu   sync.Mutex
	kwPool = map[kwKey]*kafka.Writer{}
)

func kafkaWriter(t *store.ForwardTarget) *kafka.Writer {
	key := kwKey{t.ID, t.Topic}
	kwMu.Lock()
	defer kwMu.Unlock()
	if w, ok := kwPool[key]; ok {
		return w
	}
	brokers := splitList(t.Addr)
	w := &kafka.Writer{
		Addr:         kafka.TCP(brokers...),
		Topic:        t.Topic,
		Balancer:     &kafka.LeastBytes{},
		BatchTimeout: 300 * time.Millisecond,
		BatchSize:    200,
		RequiredAcks: kafka.RequireOne,
		Async:        false,
		Compression:  kafka.Snappy,
	}
	kwPool[key] = w
	return w
}

// SendKafkaTest 发送一条测试消息，供页面的「测试连通性」使用。
func SendKafkaTest(ctx context.Context, t *store.ForwardTarget) error {
	w := kafkaWriter(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return w.WriteMessages(ctx, kafka.Message{
		Key:   []byte("tmlens-test"),
		Value: []byte(`{"source":"tmlens","test":true,"message":"TmLens 日志转发连通性测试"}`),
	})
}

func sendKafka(ctx context.Context, t *store.ForwardTarget, entries []*store.LogEntry) (int, error) {
	w := kafkaWriter(t)
	msgs := make([]kafka.Message, 0, len(entries))
	for _, e := range entries {
		key := e.Hostname
		if key == "" {
			key = "-"
		}
		msgs = append(msgs, kafka.Message{
			Key:   []byte(key),
			Value: []byte(formatLine(t, e)),
			Time:  e.TS,
		})
	}
	if err := w.WriteMessages(ctx, msgs...); err != nil {
		dropKafkaWriter(t)
		return 0, err
	}
	return len(msgs), nil
}

func dropKafkaWriter(t *store.ForwardTarget) {
	kwMu.Lock()
	defer kwMu.Unlock()
	key := kwKey{t.ID, t.Topic}
	if w, ok := kwPool[key]; ok {
		_ = w.Close()
		delete(kwPool, key)
	}
}

func splitList(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' })
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
