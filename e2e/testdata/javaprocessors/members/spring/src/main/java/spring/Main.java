package spring;

import org.springframework.boot.context.properties.ConfigurationProperties;

@ConfigurationProperties("main")
public class Main {
    private String name = "one";

    public String getName() {
        return name;
    }

    public void setName(String name) {
        this.name = name;
    }
}
