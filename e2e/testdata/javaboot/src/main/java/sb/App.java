package sb;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.WebApplicationType;
import org.springframework.context.annotation.Bean;
import org.springframework.context.annotation.Configuration;

@Configuration
public class App {
    public static void main(String[] args) throws Exception {
        SpringApplication app = new SpringApplication(App.class);
        app.setWebApplicationType(WebApplicationType.NONE);
        app.setBannerMode(org.springframework.boot.Banner.Mode.OFF);
        var ctx = app.run(args);
        // -parameters (the plugin's compiler argument) keeps the parameter's name.
        String param = Greeter.class.getMethod("greet", String.class).getParameters()[0].getName();
        System.out.println(ctx.getBean(Greeter.class).greet(args.length > 0 ? args[0] : "boot") + " param=" + param);
        ctx.close();
    }

    @Bean
    Greeter greeter() {
        return new Greeter();
    }

    public static final class Greeter {
        public String greet(String name) {
            return "hello " + name;
        }
    }
}
