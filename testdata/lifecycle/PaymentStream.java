import java.math.BigDecimal;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Properties;
import org.apache.flink.api.common.eventtime.WatermarkStrategy;
import org.apache.flink.api.common.serialization.SimpleStringSchema;
import org.apache.flink.api.common.state.MapState;
import org.apache.flink.api.common.state.MapStateDescriptor;
import org.apache.flink.configuration.Configuration;
import org.apache.flink.connector.kafka.source.KafkaSource;
import org.apache.flink.connector.kafka.source.enumerator.initializer.OffsetsInitializer;
import org.apache.flink.kafka.shaded.org.apache.kafka.clients.producer.KafkaProducer;
import org.apache.flink.kafka.shaded.org.apache.kafka.clients.producer.ProducerRecord;
import org.apache.flink.kafka.shaded.org.apache.kafka.common.serialization.StringSerializer;
import org.apache.flink.streaming.api.environment.StreamExecutionEnvironment;
import org.apache.flink.streaming.api.functions.KeyedProcessFunction;
import org.apache.flink.util.Collector;

// Bounded integration fixture. Only run against the disposable broker created by the test.
public final class PaymentStream {
    static final String TOPIC = "water-payments";

    private static void send(String address) throws Exception {
        Properties config = new Properties();
        config.put("bootstrap.servers", address);
        config.put("acks", "all");
        config.put("max.block.ms", "20000");
        try (KafkaProducer<String, String> producer = new KafkaProducer<>(
                config, new StringSerializer(), new StringSerializer())) {
            // order, detail, amount, occurrence, first visibility, source sequence.
            // Deliver the correction before the original, replay both original values.
            for (String row : List.of("A,d1,60.00,10,11,1", "A,d2,35.00,10,30,3",
                    "B,d3,20.00,14,15,4", "A,d2,40.00,10,12,2",
                    "A,d1,60.00,10,11,1", "A,d2,40.00,10,12,2")) {
                producer.send(new ProducerRecord<>(TOPIC, 0, row.substring(0, 1), row)).get();
            }
        }
    }

    public static class Snapshot extends KeyedProcessFunction<String, String, String> {
        private transient MapState<String, String> latest;

        @Override
        public void open(Configuration config) {
            latest = getRuntimeContext().getMapState(
                    new MapStateDescriptor<>("detail", String.class, String.class));
        }

        @Override
        public void processElement(String row, Context ctx, Collector<String> out) throws Exception {
            String[] item = row.split(",");
            for (int cutoff : new int[]{20, 30}) {
                if (Integer.parseInt(item[4]) > cutoff || cutoff <= ctx.timerService().currentWatermark()) continue;
                ctx.timerService().registerEventTimeTimer(cutoff);
                String key = cutoff + "/" + item[1];
                String old = latest.get(key);
                if (old == null || Integer.parseInt(old.split(",")[5]) < Integer.parseInt(item[5])) {
                    latest.put(key, row);
                }
            }
        }

        @Override
        public void onTimer(long time, OnTimerContext ctx, Collector<String> out) throws Exception {
            String value = snapshot(time, ctx);
            out.collect(value);
            if (time == 30) latest.clear();
        }

        protected String snapshot(long cutoff, OnTimerContext ctx) throws Exception {
            BigDecimal amount = BigDecimal.ZERO;
            int count = 0;
            long occurred = 0;
            for (var entry : latest.entries()) {
                if (!entry.getKey().startsWith(cutoff + "/")) continue;
                String[] item = entry.getValue().split(",");
                amount = amount.add(new BigDecimal(item[2]));
                occurred = Math.max(occurred, Long.parseLong(item[3]));
                count++;
            }
            if (count == 0) throw new IllegalStateException("Timer without details");
            return occurred + "," + cutoff + "," + cutoff + "/"
                    + ctx.getCurrentKey() + "/" + count + "/" + amount.toPlainString();
        }
    }

    public static void main(String[] args) throws Exception {
        String address = "127.0.0.1:" + Integer.parseInt(args[0]);
        send(address);
        KafkaSource<String> source = KafkaSource.<String>builder()
                .setBootstrapServers(address).setTopics(TOPIC).setGroupId("water-fixture")
                .setStartingOffsets(OffsetsInitializer.earliest()).setBounded(OffsetsInitializer.latest())
                .setValueOnlyDeserializer(new SimpleStringSchema()).build();
        StreamExecutionEnvironment env = StreamExecutionEnvironment.createLocalEnvironment(1);
        var stream = env.fromSource(source, WatermarkStrategy.noWatermarks(), "payment")
                .keyBy(row -> row.split(",")[0]).process(new Snapshot());
        List<String> results = new ArrayList<>();
        try (var rows = stream.executeAndCollect()) {
            while (rows.hasNext()) results.add(rows.next());
        }
        if (results.size() != 4) throw new IllegalStateException("Expected four snapshots");
        Collections.sort(results);
        Files.write(Path.of(args[1]), results);
    }
}
